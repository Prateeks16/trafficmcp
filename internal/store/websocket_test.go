package store

import (
	"bytes"
	"fmt"
	"sync"
	"testing"
	"time"
)

func openWebSocket(st *Store) uint64 {
	return st.Add(Session{Start: time.Now(), Status: 101, WebSocket: &WebSocket{Open: true}})
}

func text(fromClient bool, data string) Message {
	return Message{Time: time.Now(), FromClient: fromClient, Size: int64(len(data)), Data: []byte(data)}
}

func TestWebSocketLimits(t *testing.T) {
	st := New(DefaultMaxBodyBytes)
	id := openWebSocket(st)
	for i := range maxMessages + 5 {
		st.AddMessage(id, text(i%2 == 0, fmt.Sprint(i)))
	}
	s, _ := st.Get(id)
	w := s.WebSocket
	if len(w.Messages) != maxMessages || string(w.Messages[0].Data) != "5" || w.First() != 6 {
		t.Errorf("%d messages, the first is number %d: %q", len(w.Messages), w.First(), w.Messages[0].Data)
	}
	if w.Sent != 503 || w.Received != 502 || !w.Open {
		t.Errorf("counts: %d sent, %d received", w.Sent, w.Received)
	}

	big := text(false, string(bytes.Repeat([]byte("x"), 3*MaxMessage)))
	for range 100 {
		st.AddMessage(id, big)
	}
	s, _ = st.Get(id)
	w = s.WebSocket
	if got := len(w.Messages[0].Data); got != MaxMessage || w.Messages[0].Size != 3*MaxMessage {
		t.Errorf("kept %d bytes of a message of %d", got, w.Messages[0].Size)
	}
	if len(w.Messages) != maxMessageBytes/MaxMessage || w.ReceivedBytes < 100*3*MaxMessage {
		t.Errorf("%d messages, %d bytes received", len(w.Messages), w.ReceivedBytes)
	}
	// Up to 1 MiB of messages that were dropped can still be in memory.
	if memory, _ := st.Usage(); memory != w.memory() || memory > 2*maxMessageBytes+messageOverhead*maxMessages+MaxMessage {
		t.Errorf("memory = %d", memory)
	}

	st.EndWebSocket(id, 1000, "bye")
	if s, _ := st.Get(id); s.WebSocket.Open || s.WebSocket.CloseCode != 1000 || s.WebSocket.CloseReason != "bye" || !w.Open {
		t.Errorf("after the end: %+v; the older copy must not change", s.WebSocket)
	}
}

func TestWebSocketCountsTowardTheCap(t *testing.T) {
	st := New(1000)
	first := st.Add(withBody(800))
	id := openWebSocket(st)
	st.AddMessage(id, text(true, string(make([]byte, 300))))
	if _, ok := st.Get(first); ok {
		t.Error("the message did not push out the oldest session")
	}
	st.AddMessage(id, text(true, string(make([]byte, 900)))) // too much for the store
	if memory, _ := st.Usage(); memory != 0 || len(st.Since(0)) != 0 {
		t.Errorf("memory = %d, %d sessions", memory, len(st.Since(0)))
	}
	st.AddMessage(id, text(true, "late")) // its session is gone
	st.EndWebSocket(id, 1000, "")
	st.AddMessage(999, text(true, "never was"))
	st.AddMessage(st.Add(Session{}), text(true, "not a WebSocket"))
}

// Readers look at messages while new ones come from both sides. The race
// detector finds out if one of them sees memory that is still being written.
func TestWebSocketReadWhileOpen(t *testing.T) {
	st := New(DefaultMaxBodyBytes)
	id := openWebSocket(st)
	var writers, readers sync.WaitGroup
	for _, fromClient := range []bool{true, false} {
		writers.Go(func() {
			for i := range 3000 {
				st.AddMessage(id, text(fromClient, fmt.Sprint(i)))
			}
		})
	}
	done := make(chan struct{})
	for range 4 {
		readers.Go(func() {
			for {
				s, _ := st.Get(id)
				size := int64(0)
				for _, m := range s.WebSocket.Messages {
					size += int64(len(m.Data))
				}
				if size != s.WebSocket.kept {
					t.Errorf("the messages have %d bytes, want %d", size, s.WebSocket.kept)
				}
				select {
				case <-done:
					return
				default:
				}
			}
		})
	}
	writers.Wait()
	close(done)
	readers.Wait()
	if s, _ := st.Get(id); s.WebSocket.Sent != 3000 || s.WebSocket.Received != 3000 {
		t.Errorf("counts: %+v", s.WebSocket)
	}
}

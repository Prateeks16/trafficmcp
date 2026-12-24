package api

import (
	"fmt"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestWebSocketMessages(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(store.Session{Method: "GET", URL: "http://a.example/", Status: 200})
	id := st.Add(store.Session{Method: "GET", URL: "ws://a.example/", Status: 101, WebSocket: &store.WebSocket{Open: true}})
	for i := range 1005 { // five more than the store keeps
		st.AddMessage(id, store.Message{Time: time.Now(), FromClient: i%2 == 0, Size: 4, Data: fmt.Appendf(nil, "%04d", i+1)})
	}
	st.AddMessage(id, store.Message{Time: time.Now(), Binary: true, Size: 2, Data: []byte{0, 0xff}})

	var detail detailJSON
	getJSON(t, st, "/api/sessions/2", &detail)
	w := detail.WebSocket
	if w == nil || !w.Open || !detail.Open || detail.Type != "websocket" || w.Sent != 503 || w.Received != 503 || w.First != 7 || len(w.Messages) != 1000 {
		t.Fatalf("detail: %+v", detail.rowJSON)
	}
	if detail.RequestSize != 503*4 || detail.ResponseSize != 502*4+2 {
		t.Errorf("sizes: %d, %d", detail.RequestSize, detail.ResponseSize)
	}
	if m := w.Messages[0]; m.Number != 7 || m.Text != "0007" || !m.FromClient || !m.IsText {
		t.Errorf("first message: %+v", m)
	}

	var news webSocketJSON
	getJSON(t, st, "/api/sessions/2/messages?after=1004", &news)
	if len(news.Messages) != 2 || news.Messages[0].Text != "1005" || news.Messages[1].IsText || news.Messages[1].Size != 2 {
		t.Errorf("after 1004: %+v", news.Messages)
	}
	st.EndWebSocket(id, 1000, "bye")
	news = webSocketJSON{}
	getJSON(t, st, "/api/sessions/2/messages?after=1006", &news)
	if len(news.Messages) != 0 || news.Open || news.CloseCode != 1000 || news.CloseReason != "bye" {
		t.Errorf("after the end: %+v", news)
	}

	var short sessionJSON
	getJSON(t, st, "/api/requests/2", &short)
	if short.WebSocket == nil || len(short.WebSocket.Messages) != maxLastMessages || short.WebSocket.Messages[0].Number != 987 {
		t.Errorf("/api/requests/2: %+v", short.WebSocket)
	}

	for target, want := range map[string]int{
		"/api/sessions/1/messages": 404, "/api/sessions/9/messages": 404, "/api/sessions/2/messages?after=x": 400,
	} {
		if rec := get(st, "127.0.0.1:8889", target); rec.Code != want {
			t.Errorf("GET %s = %d: %s; want %d", target, rec.Code, rec.Body, want)
		}
	}
}

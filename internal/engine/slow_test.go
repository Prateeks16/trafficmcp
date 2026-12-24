package engine

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Prateeks16/trafficmcp/internal/network"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
)

// slowNetwork returns a network with these settings.
func slowNetwork(t *testing.T, text, hosts string) *network.Network {
	t.Helper()
	settings, err := network.Parse(text, hosts)
	if err != nil {
		t.Fatal(err)
	}
	n := network.New()
	if _, err := n.Set(settings); err != nil {
		t.Fatal(err)
	}
	return n
}

// bestTime returns the shortest of three times, so that a pause of the computer
// does not matter.
func bestTime(run func()) time.Duration {
	best := time.Hour
	for range 3 {
		started := time.Now()
		run()
		best = min(best, time.Since(started))
	}
	return best
}

// sized answers with as many bytes as the query says, and reads what it gets.
func sized(w http.ResponseWriter, r *http.Request) {
	io.Copy(io.Discard, r.Body)
	n := map[string]int{"small": 100_000, "large": 1_500_000}[r.URL.RawQuery]
	w.Write(make([]byte, n))
}

// 100,000 bytes at 8000 kbit/s take 100 ms, less the 20 ms that a line can catch
// up after a break. It is the same for each protocol, for both directions, for a
// body that is streamed and for one that is not.
func TestSpeedsAreRightAndNotFast(t *testing.T) {
	const delay, body, least = 50 * time.Millisecond, 100 * time.Millisecond, 75 * time.Millisecond
	mock := rules.Rule{Name: "mock", Match: rules.Match{Path: "/mock"}, Actions: rules.Actions{Mock: &rules.Mock{Status: 200, Body: strings.Repeat("x", 100_000)}}}
	replace := rules.Rule{Name: "text", Match: rules.Match{Path: "/text"}, Actions: rules.Actions{ReplaceInResponse: []redact.Replacement{{Old: "a", New: "b"}}}}
	for _, protocol := range []string{"http", "https", "h2"} {
		server := startServer(t, protocol != "http", protocol == "h2", sized)
		set := rules.NewSet(redact.New(nil))
		if err := set.Import([]rules.Rule{mock, replace}); err != nil {
			t.Fatal(err)
		}
		st, client := startProxyWithOptions(t, Options{
			InsecureUpstream: true, Rules: set, Network: slowNetwork(t, "delay=50,down=8000,up=8000", ""),
		})
		for name, run := range map[string]func(){
			"download":      func() { get(t, client, server.URL+"/?small") },
			"mock":          func() { get(t, client, server.URL+"/mock") },
			"replaced text": func() { get(t, client, server.URL+"/text?small") },
			"upload":        func() { post(t, client, server.URL, strings.Repeat("x", 100_000)) },
		} {
			got := bestTime(run)
			if got < delay+least || got > 3*(delay+body) {
				t.Errorf("%s, %s: it took %s, want about %s", protocol, name, got, delay+body)
			}
			s := last(t, st)
			for deadline := time.Now().Add(5 * time.Second); s.Slowed == nil && time.Now().Before(deadline); s = last(t, st) {
				time.Sleep(5 * time.Millisecond)
			}
			if s.Slowed == nil || s.Slowed.Added < delay+least || s.Duration < s.Slowed.Added {
				t.Errorf("%s, %s: stored as %+v, in %s", protocol, name, s.Slowed, s.Duration)
			}
		}
	}
}

// The start of a small response is there long before its end, as over a real network.
// 100,000 bytes take a second here. In one piece, the first byte would come with the
// last one.
func TestSmallResponseComesInPieces(t *testing.T) {
	server := startServer(t, false, false, sized)
	_, client := startProxyWithOptions(t, Options{Network: slowNetwork(t, "down=800", "")})
	longest := time.Duration(0) // of three, as a pause of the computer can hide one
	for range 3 {
		res, err := client.Get(server.URL + "/?small")
		if err != nil {
			t.Fatal(err)
		}
		_, firstErr := io.ReadFull(res.Body, make([]byte, 1))
		started := time.Now()
		_, restErr := io.Copy(io.Discard, res.Body)
		longest = max(longest, time.Since(started))
		res.Body.Close()
		if firstErr != nil || restErr != nil {
			t.Fatal(firstErr, restErr)
		}
	}
	if longest < 200*time.Millisecond {
		t.Errorf("all but the first byte took only %s", longest)
	}
}

// Two downloads share the line, so together they take twice as long.
func TestDownloadsShareTheLineAndAreNotFast(t *testing.T) {
	server := startServer(t, false, false, sized)
	_, client := startProxyWithOptions(t, Options{Network: slowNetwork(t, "down=4000", "")})
	got := bestTime(func() {
		var both sync.WaitGroup
		for range 2 {
			both.Go(func() {
				if res, err := client.Get(server.URL + "/?small"); err == nil {
					io.Copy(io.Discard, res.Body)
					res.Body.Close()
				}
			})
		}
		both.Wait()
	})
	if got < 270*time.Millisecond || got > 1200*time.Millisecond {
		t.Errorf("2 x 100 KB took %s, want about 400 ms", got)
	}
}

// Other hosts, and trafficmcp itself, stay as they are, and have no mark.
func TestOnlySomeHostsAreSlow(t *testing.T) {
	server := startServer(t, false, false, echo)
	slow := slowNetwork(t, "offline", "*.example.com")
	set := rules.NewSet(redact.New(nil))
	st, client := startProxyWithOptions(t, Options{Network: slow, Rules: set})
	if status, _ := post(t, client, server.URL, "hello"); status != 201 || last(t, st).Slowed != nil {
		t.Errorf("got %d, stored %+v", status, last(t, st).Slowed)
	}
	slow.Set(network.Settings{Preset: network.Offline})
	set.Reserve(server.host)
	if status, _ := post(t, client, server.URL, "hello"); status != 201 {
		t.Errorf("our own page is offline too: %d", status)
	}
}

func TestOfflineRequests(t *testing.T) {
	for _, protocol := range []string{"http", "https", "h2"} {
		server := startServer(t, protocol != "http", protocol == "h2", echo)
		st, client := startProxyWithOptions(t, Options{InsecureUpstream: true, Network: slowNetwork(t, "offline", "")})
		if res, err := client.Post(server.URL, "text/plain", strings.NewReader("hello")); err == nil {
			res.Body.Close()
			t.Errorf("%s: got an answer: %s", protocol, res.Status)
		}
		s := waitForSession(t, st)
		if s.Status != 0 || !strings.Contains(s.Error, "simulated network") || s.Slowed == nil {
			t.Errorf("%s: stored %d, %q, %+v", protocol, s.Status, s.Error, s.Slowed)
		}
	}
}

// When the network changes, a transfer that is under way feels it: it stops when
// it goes offline, and it is fast again when it is turned off.
func TestChangeDuringTransfer(t *testing.T) {
	for _, protocol := range []string{"http", "https", "h2"} {
		server := startServer(t, protocol != "http", protocol == "h2", sized)
		for _, preset := range []string{network.Offline, ""} {
			slow := slowNetwork(t, "down=80", "") // 1.5 MB would take 150 seconds
			st, client := startProxyWithOptions(t, Options{InsecureUpstream: true, Network: slow})
			res, err := client.Get(server.URL + "/?large")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(res.Body, make([]byte, 100)); err != nil {
				t.Fatal(err)
			}
			slow.Set(network.Settings{Preset: preset})
			rest, err := io.ReadAll(res.Body)
			res.Body.Close()
			s := waitForSession(t, st)
			if preset == "" {
				if err != nil || len(rest) != 1_500_000-100 || s.Error != "" || s.Slowed == nil {
					t.Errorf("%s, turned off: %d bytes, %v; stored %q, %+v", protocol, len(rest), err, s.Error, s.Slowed)
				}
			} else if err == nil || !strings.Contains(s.Error, "simulated network") {
				t.Errorf("%s, offline: the client got %d bytes, %v; stored %q", protocol, len(rest), err, s.Error)
			}
		}
	}
}

// It works the other way round, too: turned on during a transfer.
func TestTurnedOnDuringTransfer(t *testing.T) {
	release := make(chan struct{})
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: one\n\n")
		w.(http.Flusher).Flush()
		<-release
		io.WriteString(w, "data: two\n\n")
	})
	n := network.New()
	st, client := startProxyWithOptions(t, Options{Network: n})
	res, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	io.ReadFull(res.Body, make([]byte, 11))
	n.Set(network.Settings{Preset: network.Custom, DownKbps: 100})
	close(release)
	if rest, err := io.ReadAll(res.Body); err != nil || string(rest) != "data: two\n\n" {
		t.Errorf("got %q, %v", rest, err)
	}
	if s := waitForSession(t, st); s.Slowed == nil {
		t.Error("the session does not say that it was slowed")
	}
}

// Whoever sends more than the line takes has to wait. Nothing piles up here.
func TestSlowTransferTakesLittleMemory(t *testing.T) {
	sent := counter{new(atomic.Int64)}
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.MultiWriter(w, sent), io.LimitReader(zeros{}, 200<<20))
	})
	engine, st, client := startEngine(t, Options{Network: slowNetwork(t, "down=80", "")})
	ctx, cancel := context.WithCancel(t.Context())
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL, nil)
	res, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	time.Sleep(300 * time.Millisecond)
	if got := sent.bytes.Load(); got > 20<<20 {
		t.Errorf("the server could send %d MB", got>>20)
	}
	// The client gives up, and that ends all of it soon.
	cancel()
	if open := engine.Settle(5 * time.Second); open != 0 {
		t.Errorf("%d exchanges are still open", open)
	}
	if s := waitForSession(t, st); s.Slowed == nil || s.Error == "" {
		t.Errorf("stored %+v, %q", s.Slowed, s.Error)
	}
}

// A client that gives up during the delay must not be waited for.
func TestClientLeavesDuringDelay(t *testing.T) {
	server := startServer(t, true, false, echo)
	engine, _, client := startEngine(t, Options{InsecureUpstream: true, Network: slowNetwork(t, "delay=60000", "")})
	client.Timeout = 200 * time.Millisecond
	if _, err := client.Get(server.URL); err == nil {
		t.Error("no timeout")
	}
	client.CloseIdleConnections()
	if open := engine.Settle(5 * time.Second); open != 0 {
		t.Errorf("%d exchanges are still open", open)
	}
}

func TestSlowTunnelAndWebSocketAreNotFast(t *testing.T) {
	server := startServer(t, true, false, echoAll)
	host := server.host
	for name, passthrough := range map[string][]string{"tunnel": {"127.0.0.1"}, "decrypted": nil} {
		slow := slowNetwork(t, "delay=100,down=1600,up=1600", "")
		st, client := startProxyWithOptions(t, Options{InsecureUpstream: true, Passthrough: passthrough, Network: slow})
		transport := client.Transport.(*http.Transport)
		dialer := websocket.Dialer{Proxy: transport.Proxy, TLSClientConfig: transport.TLSClientConfig.Clone()}
		dialer.TLSClientConfig.InsecureSkipVerify = true
		dialer.TLSClientConfig.NextProtos = nil
		started := time.Now()
		conn, _, err := dialer.Dial("wss://"+host, nil)
		if err != nil {
			t.Fatal(err)
		}
		if took := time.Since(started); took < 100*time.Millisecond {
			t.Errorf("%s: it was open after %s", name, took)
		}
		conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		// 40,000 bytes at 1600 kbit/s take 200 ms, up and down again.
		message := bytes.Repeat([]byte("x"), 40_000)
		took := bestTime(func() {
			conn.WriteMessage(websocket.TextMessage, message)
			if _, got, err := conn.ReadMessage(); err != nil || !bytes.Equal(got, message) {
				t.Errorf("%s: got %d bytes, %v", name, len(got), err)
			}
		})
		if took < 170*time.Millisecond || took > 1500*time.Millisecond {
			t.Errorf("%s: the message took %s, want about 400 ms", name, took)
		}
		slow.Set(network.Settings{Preset: network.Offline})
		conn.WriteMessage(websocket.TextMessage, message)
		if _, _, err := conn.ReadMessage(); err == nil {
			t.Errorf("%s: a message came through while offline", name)
		}
		conn.Close()
		s := waitForSession(t, st)
		if s.WebSocket != nil { // which is in the store from the beginning
			s = waitForEnd(t, st, 1)
		}
		if s.Slowed == nil {
			t.Errorf("%s: the session does not say that it was slowed", name)
		}
	}
}

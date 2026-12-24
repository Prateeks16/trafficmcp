package engine

import (
	"crypto/tls"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/network"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
)

// closing answers in the way that the path says, and closes the connection after it.
// The path "/broken" stops in the middle.
func closing(w http.ResponseWriter, r *http.Request) {
	size, _ := strconv.Atoi(r.URL.Query().Get("size"))
	body := make([]byte, size)
	w.Header().Set("Connection", "close")
	w.Header().Set("Content-Type", r.URL.Query().Get("type"))
	switch r.URL.Path {
	case "/length":
		w.Header().Set("Content-Length", strconv.Itoa(size))
		w.Write(body)
	case "/chunked":
		w.Write(body)
		w.(http.Flusher).Flush()
	case "/broken":
		w.Write(body)
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	case "/until-close": // as in HTTP/1.0, where only the end of the connection ends the body
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		io.WriteString(conn, "HTTP/1.0 200 OK\r\n\r\n"+string(body))
		if secure, ok := conn.(*tls.Conn); ok {
			secure.CloseWrite()
		}
		conn.Close()
	}
}

// getAll sends a request 40 times, this many at once, and returns how many answers
// broke off, with the error of one. A 502 is no such answer: the proxy gives it if a
// server closes its connection just when the next request is on its way.
func getAll(client *http.Client, address string, size, atOnce int) (broken int, err error) {
	var mu sync.Mutex
	var all sync.WaitGroup
	for range atOnce {
		all.Go(func() {
			for range 40 / atOnce {
				got, getErr := 0, error(nil)
				if res, resErr := client.Get(address); resErr != nil {
					getErr = resErr
				} else {
					n, readErr := io.Copy(io.Discard, res.Body)
					res.Body.Close()
					if got, getErr = int(n), readErr; res.StatusCode == http.StatusBadGateway {
						got = size
					}
				}
				mu.Lock()
				if getErr != nil || got != size {
					broken, err = broken+1, getErr
				}
				mu.Unlock()
			}
		})
	}
	all.Wait()
	return broken, err
}

// A server that closes its connection after the last byte must not end the one to the
// client: the client does not have that byte yet.
func TestEndOfServerDoesNotCutTheAnswer(t *testing.T) {
	for _, protocol := range []string{"http", "https", "h2"} {
		server := startServer(t, protocol != "http", protocol == "h2", closing)
		for _, settings := range []string{"delay=1", "down=80000", ""} {
			opts := Options{InsecureUpstream: true}
			if settings != "" {
				opts.Network = slowNetwork(t, settings, "")
			}
			st, client := startProxyWithOptions(t, opts)
			atOnce := 4
			if protocol == "h2" {
				// They would share one connection to the server, and go-mitmproxy loses
				// the others when a server closes that after one of them.
				atOnce = 1
			}
			for path, size := range map[string]int{
				"/length?size=300": 300, "/chunked?size=300": 300, "/chunked?size=300&type=text/event-stream": 300,
				"/until-close?size=300": 300, "/chunked?size=1200000": 1_200_000, "/length?size=1200000": 1_200_000,
			} {
				if protocol == "h2" && strings.HasPrefix(path, "/until-close") {
					continue // there is no such thing
				}
				streamed := settings != "" || size > 1<<20 || strings.HasSuffix(path, "stream")
				if !streamed || size > 1<<20 && settings == "down=80000" {
					continue // it comes as a whole, and never had this problem, or it takes too long
				}
				if broken, err := getAll(client, server.URL+path, size, atOnce); broken > 0 {
					t.Errorf("%s, network %q, %s: %d of 40 broke off: %v", protocol, settings, path, broken, err)
				}
			}
			for _, s := range st.Since(0) {
				if settings != "" && s.Error != "" {
					t.Errorf("%s, network %q, %s: stored with the error %q", protocol, settings, s.URL, s.Error)
				}
			}
		}
	}
}

// If the server breaks off, the client must see that, and the session must say it.
func TestBrokenAnswerStaysBroken(t *testing.T) {
	for _, protocol := range []string{"http", "https", "h2"} {
		server := startServer(t, protocol != "http", protocol == "h2", closing)
		st, client := startProxyWithOptions(t, Options{InsecureUpstream: true, Network: slowNetwork(t, "down=80000", "")})
		res, err := client.Get(server.URL + "/broken?size=300")
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err == nil || len(got) != 300 {
			t.Errorf("%s: the client got %d bytes, %v", protocol, len(got), err)
		}
		if s := waitForSession(t, st); s.Error == "" || len(s.ResponseBody) != 300 {
			t.Errorf("%s: stored %d bytes, %q", protocol, len(s.ResponseBody), s.Error)
		}
	}
}

// Nothing gets through once it is offline, also if there is no body that would wait.
func TestGoingOffline(t *testing.T) {
	var hits atomic.Int64
	arrived, goOn := make(chan bool, 1), make(chan bool)
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/wait" {
			arrived <- true
			<-goOn
		}
		w.WriteHeader(http.StatusNoContent)
	})
	slow := slowNetwork(t, "delay=60000", "")
	st, client := startProxyWithOptions(t, Options{Network: slow})
	offline := network.Settings{Preset: network.Offline}

	time.AfterFunc(100*time.Millisecond, func() { slow.Set(offline) })
	if res, err := client.Get(server.URL + "/"); err == nil || hits.Load() != 0 {
		t.Errorf("during the delay: got %v, and the server %d requests", res, hits.Load())
	}
	if s := waitForSession(t, st); !strings.Contains(s.Error, "simulated network") {
		t.Errorf("during the delay: stored %q", s.Error)
	}

	slow.Set(network.Settings{})
	go func() {
		<-arrived
		slow.Set(offline)
		goOn <- true
	}()
	if res, err := client.Get(server.URL + "/wait"); err == nil {
		t.Errorf("before the answer: got %s", res.Status)
	}
}

// A breakpoint needs all of the response, so that one waits as a whole.
func TestBreakpointOnSlowNetwork(t *testing.T) {
	server := startServer(t, false, false, sized)
	l := newPauseLabWith(t, Options{Network: slowNetwork(t, "down=8000", "")}, pauseRule("response"))
	done := l.start(t.Context(), "GET", server.URL+"/?small", "")
	w := l.next("response")
	if len(w.Message.Body) != 100_000 {
		t.Errorf("only %d bytes can be edited", len(w.Message.Body))
	}
	edited := w.Message
	edited.Body = []byte("edited")
	l.decide(w, breakpoints.Decision{Action: breakpoints.Edit, Message: edited})
	if got := <-done; got.err != nil || got.body != "edited" {
		t.Errorf("the client got %d bytes, %v", len(got.body), got.err)
	}
}

// The hosts in the settings are those that the program asks for, wherever a rule leads
// the request.
func TestRedirectedRequestIsAsSlowAsAsked(t *testing.T) {
	changed := network.New() // turned on when the rule has led the request elsewhere already
	server := startServer(t, false, false, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/change" {
			changed.Set(network.Settings{Preset: network.Custom, DownKbps: 80_000, Hosts: []string{"asked.test"}})
		}
		echo(w, r)
	})
	rule := rules.Rule{Name: "elsewhere", Match: rules.Match{Host: "asked.test"}, Actions: rules.Actions{MapRemote: server.URL}}
	for hosts, want := range map[string]bool{"asked.test": true, "127.0.0.1": false, "": true} {
		set := rules.NewSet(redact.New(nil))
		if err := set.Import([]rules.Rule{rule}); err != nil {
			t.Fatal(err)
		}
		slow, path := changed, "change"
		if hosts != "" {
			slow, path = slowNetwork(t, "delay=1", hosts), ""
		}
		st, client := startProxyWithOptions(t, Options{Rules: set, Network: slow})
		if status, _ := post(t, client, "http://asked.test/"+path, "hello"); status != 201 {
			t.Fatalf("got %d", status)
		}
		if s := waitForSession(t, st); (s.Slowed != nil) != want {
			t.Errorf("%q: slowed %+v, want %v", hosts, s.Slowed, want)
		}
	}
}

// What the proxy remembers about an exchange has to go with it, however it ended.
func TestSlowdownsAreForgotten(t *testing.T) {
	server := startServer(t, false, false, sized)
	slow := slowNetwork(t, "delay=1", "")
	engine, _, client := startEngine(t, Options{Network: slow})
	for _, settings := range []string{"delay=1", "offline"} {
		parsed, _ := network.Parse(settings, "")
		slow.Set(parsed)
		for range 5 {
			if res, err := client.Get(server.URL + "/?small"); err == nil {
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
			}
		}
	}
	if open := engine.Settle(5 * time.Second); open != 0 {
		t.Fatalf("%d exchanges are open", open)
	}
	for _, addon := range engine.proxy.Addons {
		if c, ok := addon.(*capture); ok {
			c.slowdowns.Range(func(_, _ any) bool {
				t.Error("one is still there")
				return false
			})
		}
	}
}

// A WebSocket connection is in the store from the beginning. What slowed it after that
// comes at its end.
func TestLateSlowdownOfWebSocketIsStored(t *testing.T) {
	server := startServer(t, true, false, echoAll)
	slow := network.New()
	st, client := startProxyWithOptions(t, Options{InsecureUpstream: true, Network: slow})
	transport := client.Transport.(*http.Transport)
	dialer := websocket.Dialer{Proxy: transport.Proxy, TLSClientConfig: transport.TLSClientConfig.Clone()}
	dialer.TLSClientConfig.InsecureSkipVerify, dialer.TLSClientConfig.NextProtos = true, nil
	conn, _, err := dialer.Dial("wss://"+server.host, nil)
	if err != nil {
		t.Fatal(err)
	}
	slow.Set(network.Settings{Preset: network.Custom, UpKbps: 1600})
	conn.WriteMessage(websocket.TextMessage, make([]byte, 20_000))
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if s := waitForEnd(t, st, 1); s.Slowed == nil || s.Slowed.Added < 50*time.Millisecond {
		t.Errorf("stored %+v", s.Slowed)
	}
}

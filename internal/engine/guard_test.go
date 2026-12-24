package engine

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// protect lets a server stand for our own API. Only the guard knows it: these
// tests are for the case that the check of the written address has a hole.
func protect(engine *Engine, own *countingServer) { engine.Protect(own.Listener.Addr()) }

// waysTo returns addresses that all lead to a port of this machine.
func waysTo(scheme, port string) []string {
	var ways []string
	for _, host := range []string{"127.0.0.1:", "127.0.0.1:0", "localhost:", "LOCALHOST.:00", "0.0.0.0:", "[::ffff:127.0.0.1]:", "[::]:"} {
		ways = append(ways, scheme+"://"+host+port)
	}
	return ways
}

func TestReplayIsGuarded(t *testing.T) {
	for _, secure := range []bool{false, true} {
		own := startServer(t, secure, true, echo)
		engine, st, client := startEngine(t, Options{InsecureUpstream: true})
		protect(engine, own)
		scheme, _, _ := strings.Cut(own.URL, ":")
		_, port, _ := net.SplitHostPort(own.host)
		// The user can go there, and leaves an open connection behind.
		if status, _ := post(t, client, own.URL, "x"); status != 201 {
			t.Fatal(status)
		}
		before := own.connections.Load()
		for _, address := range waysTo(scheme, port) {
			id, err := engine.Replay(t.Context(), newRequest(t, "POST", address+"/api/rules", "{}"), store.Replay{Of: 1})
			if err != nil {
				t.Errorf("%s: %v", address, err)
			}
			if s, _ := st.Get(id); !strings.Contains(s.Error, "trafficmcp itself") || s.Status != 0 {
				t.Errorf("%s: status %d, error %q", address, s.Status, s.Error)
			}
		}
		if n := own.connections.Load(); n != before {
			t.Errorf("secure %v: replays made %d connections to our own port", secure, n-before)
		}
	}
}

func TestMapRemoteOfAgentIsGuarded(t *testing.T) {
	for _, secure := range []bool{false, true} {
		own := startServer(t, secure, false, echo)
		for _, asked := range []*countingServer{startServer(t, false, false, echo), startServer(t, true, false, echo)} {
			set := rules.NewSet(redact.New(nil))
			engine, st, client := startEngine(t, Options{InsecureUpstream: true, Rules: set})
			protect(engine, own)
			rule, err := set.Add(rules.Rule{By: rules.Agent, Match: rules.Match{Host: asked.host}, Actions: rules.Actions{MapRemote: own.URL}}, rules.Usual)
			if err != nil {
				t.Fatal(err)
			}
			post(t, client, asked.URL, "x")
			if s := last(t, st); own.connections.Load() != 0 || !strings.Contains(s.Error, "trafficmcp itself") {
				t.Errorf("%s to %s: %d connections, error %q", asked.URL, own.URL, own.connections.Load(), s.Error)
			}
			// The same rule of the user works.
			if _, _, err := set.Delete(rule.ID, rules.User); err != nil {
				t.Fatal(err)
			}
			add := rules.Rule{Match: rules.Match{Host: asked.host}, Actions: rules.Actions{MapRemote: own.URL}}
			if _, err := set.Add(add, rules.Usual); err != nil {
				t.Fatal(err)
			}
			if status, _ := post(t, client, asked.URL, "x"); status != 201 || own.connections.Load() == 0 {
				t.Errorf("the rule of the user does not work: %d", status)
			}
			own.connections.Store(0)
			client.CloseIdleConnections()
			engine.Close()
		}
	}
}

// Every server on this machine is told that an agent has caused a request, since
// it can be another trafficmcp. All others are not.
func TestMarkForLoopback(t *testing.T) {
	tell := func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s %q", r.Proto, r.Host, r.Header.Values(loopback.AgentHeader))
	}
	for _, http2 := range []bool{false, true} {
		server := startServer(t, true, http2, tell)
		_, port, _ := net.SplitHostPort(server.host)
		set := rules.NewSet(redact.New(nil))
		options, marks := Options{InsecureUpstream: true, Rules: set}, map[string]string{"127.0.0.1:" + port: `["1"]`, "LocalHost:" + port: `["1"]`}
		if !http2 { // through an upstream proxy, there is only HTTP/1.1
			corp := startCorpProxy(t, false)
			corp.hosts = map[string]string{"far.test:443": server.host}
			options.Upstream, marks["far.test"] = corp.url(corpPassword), "[]"
		}
		engine, st, client := startEngine(t, options)
		for host, mark := range marks {
			request := newRequest(t, "POST", "https://"+host+"/a", "x")
			request.Header.Set(loopback.AgentHeader, "0")
			id, err := engine.Replay(t.Context(), request, store.Replay{Of: 1})
			s, _ := st.Get(id)
			if got := string(s.ResponseBody); err != nil || !strings.HasSuffix(got, " "+host+" "+mark) || strings.HasPrefix(got, "HTTP/2") != http2 {
				t.Errorf("replay to %s: %v, %s, %s", host, err, got, s.Error)
			}
		}
		for _, by := range []rules.Maker{rules.User, rules.Agent} {
			rule, err := set.Add(rules.Rule{By: by, Match: rules.Match{Host: "app.test"}, Actions: rules.Actions{MapRemote: server.URL}}, rules.Usual)
			if err != nil {
				t.Fatal(err)
			}
			if _, body := get(t, client, "http://app.test/"); strings.HasSuffix(body, `["1"]`) != (by == rules.Agent) {
				t.Errorf("map_remote by %s: %s", by, body)
			}
			set.Delete(rule.ID, rules.User)
		}
	}
}

func TestNamesLoopback(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST:80": true, "[::1]:80": true, "127.1.2.3": true, "[::ffff:127.0.0.1]:80": true,
		"\uff4c\uff4f\uff43\uff41\uff4c\uff48\uff4f\uff53\uff54:80": true, // Go sends "localhost:80"
		"example.com": false, "10.0.0.1:80": false, "localhost.example.com": false,
	} {
		if got := namesLoopback(host); got != want {
			t.Errorf("%q: %v", host, got)
		}
	}
}

// The upstream proxy can run on this machine, and it connects by itself.
func TestGuardWithUpstreamProxy(t *testing.T) {
	own := startServer(t, false, false, echo)
	g := &guard{own: []netip.AddrPort{own.Listener.Addr().(*net.TCPAddr).AddrPort()}, upstream: &upstream{}}
	_, port, _ := net.SplitHostPort(own.host)
	for address, refused := range map[string]bool{
		"http://localhost:" + port: true, "http://127.0.0.1:0" + port: true, "http://localhost:1": false, "http://does-not-exist.invalid:" + port: false,
	} {
		target, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if err := g.checkUpstream((&http.Request{URL: target}).WithContext(t.Context())); (err != nil) != refused {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestReplayThroughUpstreamProxyIsGuarded(t *testing.T) {
	corp := startCorpProxy(t, false)
	engine, st, _ := startEngine(t, Options{Upstream: corp.url("p@ss:word"), InsecureUpstream: true})
	own := startServer(t, false, false, echo)
	protect(engine, own)
	id, err := engine.Replay(t.Context(), newRequest(t, "POST", own.URL, "x"), store.Replay{Of: 1})
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := st.Get(id); own.connections.Load() != 0 || !strings.Contains(s.Error, "trafficmcp itself") {
		t.Errorf("%d connections, error %q", own.connections.Load(), s.Error)
	}
}

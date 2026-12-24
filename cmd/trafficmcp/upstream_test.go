package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const upstreamPassword = "Tr0ub4dor"

// startApp runs trafficmcp with these flags, and returns the address of its API
// and a client that goes through its proxy.
func startApp(t *testing.T, s settings) (*app, string, *http.Client) {
	t.Helper()
	apiListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.listen = "127.0.0.1:0"
	a, err := newApp(s, apiListener)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.serve(t.Context()) }()
	t.Cleanup(func() {
		<-done
		a.closeListeners()
	})
	proxy := &url.URL{Scheme: "http", Host: a.proxyListener.Addr().String()}
	return a, "http://" + apiListener.Addr().String(), &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}}
}

// The password of the upstream proxy must not show up in anything that
// trafficmcp prints, stores or serves, whether the login works or not.
func TestUpstreamPasswordStaysSecret(t *testing.T) {
	var refuse atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", r.Header.Get("Proxy-Authorization"))
		if user, password, _ := r.BasicAuth(); refuse.Load() || user != "ada" || password != upstreamPassword {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		w.Write([]byte("hello from " + r.URL.Host))
	}))
	defer upstream.Close()
	withLogin := strings.Replace(upstream.URL, "://", "://ada:"+upstreamPassword+"@", 1)

	for _, where := range []string{"flag", "variable"} {
		t.Run(where, func(t *testing.T) {
			refuse.Store(false)
			var s settings
			if where == "flag" {
				s.upstream = withLogin
			} else {
				t.Setenv(upstreamVariable, withLogin)
			}
			a, address, client := startApp(t, s)
			var out bytes.Buffer
			a.printAddresses(&out)
			if !strings.Contains(out.String(), "Upstream proxy: "+upstream.URL) {
				t.Errorf("printed: %s", &out)
			}

			response, err := client.Get("http://somewhere.test/")
			if err != nil {
				t.Fatal(err)
			}
			out.ReadFrom(response.Body)
			if !strings.Contains(out.String(), "hello from somewhere.test") {
				t.Errorf("got %d, %s", response.StatusCode, &out)
			}
			refuse.Store(true)
			if response, err = client.Get("http://somewhere.test/"); err != nil || response.StatusCode != http.StatusBadGateway {
				t.Errorf("after a refused login: %v, %v", response, err)
			}
			if _, err := client.Get("https://somewhere.test/"); err == nil {
				t.Error("HTTPS works after a refused login")
			}

			for deadline := time.Now().Add(10 * time.Second); a.sessions.LastID() < 3; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("%d sessions, want 3", a.sessions.LastID())
				}
			}
			for _, path := range []string{"/api/sessions", "/api/sessions/1", "/api/sessions/2", "/api/sessions/3", "/api/requests/2", "/api/requests/3", "/api/har", "/api/changes"} {
				response, err := http.Get(address + path)
				if err != nil {
					t.Fatal(err)
				}
				if response.StatusCode != http.StatusOK {
					t.Errorf("GET %s = %d", path, response.StatusCode)
				}
				out.ReadFrom(response.Body)
				response.Body.Close()
			}
			if !strings.Contains(out.String(), "refused the login") {
				t.Errorf("nothing says that the upstream proxy refused the login: %s", &out)
			}
			login := "YWRhOlRyMHViNGRvcg" // both together in base64, as they are sent
			if text := out.String(); strings.Contains(text, upstreamPassword) || strings.Contains(text, login) {
				t.Errorf("the password shows up in: %s", text)
			}
		})
	}
}

func TestUpstreamProblems(t *testing.T) {
	for _, tt := range []struct{ upstream, variable, want string }{
		{"socks5://ada:" + upstreamPassword + "@proxy.test:1080", "", "-upstream: "},
		{"http://ada:" + upstreamPassword + "@proxy.test:port", "", "-upstream: "},
		{"", "ftp://ada:" + upstreamPassword + "@proxy.test:21", upstreamVariable + ": "},
	} {
		t.Setenv(upstreamVariable, tt.variable)
		_, err := newCapture(settings{listen: "127.0.0.1:0", upstream: tt.upstream})
		if err == nil || !strings.HasPrefix(err.Error(), tt.want) || strings.Contains(err.Error(), upstreamPassword) {
			t.Errorf("%q, %q: %v", tt.upstream, tt.variable, err)
		}
	}

	// A proxy that sends everything to itself would never end.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	_, err = newCapture(settings{listen: address, upstream: "http://" + strings.Replace(address, "127.0.0.1", "localhost", 1)})
	if err == nil || !strings.Contains(err.Error(), "itself") {
		t.Errorf("upstream is the proxy itself: %v", err)
	}
}

func TestRecordUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("from the upstream proxy"))
	}))
	defer upstream.Close()
	file := filepath.Join(t.TempDir(), "out.har")
	t.Setenv(recordedVariable, "1")
	t.Setenv(upstreamVariable, upstream.URL)
	code := record(t.Context(), []string{"-har", file, "--", os.Args[0], "get", "http://somewhere.test/"})
	data, _ := os.ReadFile(file)
	if code != 0 || !bytes.Contains(data, []byte("from the upstream proxy")) {
		t.Errorf("exit code %d, %s", code, data)
	}
}

// With a trafficmcp that already runs, "mcp" only connects to it, and has to say
// that it does not use the upstream proxy.
func TestIgnoredUpstream(t *testing.T) {
	for _, tt := range []struct{ flag, variable, want string }{
		{"", "", ""}, {"http://proxy.test:8080", "", "-upstream has"}, {"", "http://proxy.test:8080", upstreamVariable + " has"},
	} {
		t.Setenv(upstreamVariable, tt.variable)
		var out bytes.Buffer
		printIgnored(&out, settings{upstream: tt.flag})
		if !strings.HasPrefix(out.String(), tt.want) || (tt.want == "") != (out.Len() == 0) {
			t.Errorf("flag %q, variable %q: %q", tt.flag, tt.variable, &out)
		}
	}
}

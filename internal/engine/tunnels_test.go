package engine

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/hosts"
	"github.com/Prateeks16/trafficmcp/internal/process"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestPassthroughPatterns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "passthrough.txt")
	if err := os.WriteFile(path, []byte("# comment\n*.example.test # all subdomains\n ONE.TEST\n"), 0600); err != nil {
		t.Fatal(err)
	}
	patterns, err := Passthrough(path, "two.test, 127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	tunnels := newTunnels(store.New(0), patterns)
	for address, want := range map[string]string{
		"one.test:443": "listed", "Two.test.:443": "listed", "127.0.0.1:123": "listed",
		"deep.sub.example.test:443": "listed", "example.test:443": "", "notexample.test:443": "",
		"sub.example.test.other:443": "", "other.test:443": "",
	} {
		if got := tunnels.reason(hosts.Name(address)); got != want {
			t.Errorf("%s = %q, want %q", address, got, want)
		}
	}
}

func TestAutomaticPassthroughExpires(t *testing.T) {
	now := time.Now()
	tunnels := newTunnels(store.New(0), nil)
	tunnels.now = func() time.Time { return now }
	tunnels.considerFallback("test.example")
	now = now.Add(5*time.Minute - time.Nanosecond)
	if got := tunnels.reason("test.example"); got != "auto" {
		t.Fatalf("before expiry: %q", got)
	}
	now = now.Add(time.Nanosecond)
	if got := tunnels.reason("test.example"); got != "" {
		t.Fatalf("at expiry: %q", got)
	}
}

func TestTLSRejectionPreservesDecryption(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(echo))
	defer upstream.Close()
	address := strings.Replace(upstream.URL, "127.0.0.1", "localhost", 1)
	for _, tc := range []struct {
		name         string
		priorSuccess bool
		noAuto       bool
	}{
		{name: "already decrypted", priorSuccess: true},
		{name: "automatic fallback disabled", noAuto: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, trusted := startProxyWithOptions(t, Options{InsecureUpstream: true, NoAutoPassthrough: tc.noAuto})
			if tc.priorSuccess {
				if status, _ := post(t, trusted, address, "before"); status != 201 {
					t.Fatalf("first request: status %d", status)
				}
				trusted.CloseIdleConnections()
			}
			cursor := st.LastID()
			untrustedTransport := trusted.Transport.(*http.Transport).Clone()
			defer untrustedTransport.CloseIdleConnections()
			untrustedTransport.TLSClientConfig.RootCAs = x509.NewCertPool()
			untrusted := &http.Client{Transport: untrustedTransport, Timeout: 5 * time.Second}
			if response, err := untrusted.Get(address); err == nil {
				response.Body.Close()
				t.Fatal("untrusted client accepted the proxy certificate")
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := st.Wait(ctx, cursor); err != nil {
				t.Fatal(err)
			}
			failure, ok := st.Get(cursor + 1)
			if !ok || failure.Method != "CONNECT" || !strings.Contains(failure.Error, "may not trust the trafficmcp CA") {
				t.Fatalf("no useful failed CONNECT: %+v", failure)
			}
			if status, reply := post(t, trusted, address, "after"); status != 201 || reply != "after" {
				t.Fatalf("trusted client after rejection: status %d, body %q", status, reply)
			}
			s, ok := st.Get(cursor + 2)
			if !ok || !s.Decrypted || s.TunnelReason != "" {
				t.Fatalf("trusted client was not decrypted: %+v", s)
			}
		})
	}
}

func TestPinnedTLSTunnel(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(echo))
	defer upstream.Close()
	address := strings.Replace(upstream.URL, "127.0.0.1", "localhost", 1)

	for _, reason := range []string{"listed", "auto"} {
		t.Run(reason, func(t *testing.T) {
			var list []string
			if reason == "listed" {
				list = []string{"localhost"}
			}
			st, client := startProxy(t, true, list...)
			transport := client.Transport.(*http.Transport)
			transport.TLSClientConfig = &tls.Config{
				// Match the test server's exact certificate, regardless of the
				// host name baked into the httptest certificate.
				InsecureSkipVerify: true,
				VerifyConnection: func(state tls.ConnectionState) error {
					if !bytes.Equal(state.PeerCertificates[0].Raw, upstream.Certificate().Raw) {
						// The name of a program that hangs up at once is not always found.
						time.Sleep(100 * time.Millisecond)
						return fmt.Errorf("peer certificate did not match the pin")
					}
					return nil
				},
			}
			var failed uint64
			if reason == "auto" {
				res, err := client.Get(address)
				if err == nil {
					res.Body.Close()
					t.Fatal("client accepted the proxy certificate")
				}
				failure := waitForSession(t, st)
				if failure.Status != 0 || failure.Error == "" || failure.TunnelReason != "" {
					t.Fatalf("rejected handshake: %+v", failure)
				}
				if process.Patience > 0 && failure.Sender.Process().Name == "" {
					t.Error("it does not say which program rejected it")
				}
				failed = failure.ID
			}
			const message = "content through the encrypted tunnel"
			if status, reply := post(t, client, address, message); status != 201 || reply != message {
				t.Fatalf("got %d %q", status, reply)
			}
			time.Sleep(20 * time.Millisecond) // the clock of Windows moves in steps, and the tunnel has to take some time
			transport.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := st.Wait(ctx, failed); err != nil {
				t.Fatal(err)
			}
			tunnel, ok := st.Get(failed + 1)
			authority, _ := url.Parse(address)
			if !ok || tunnel.TunnelReason != reason || tunnel.Decrypted || tunnel.URL != authority.Host ||
				tunnel.RequestSize <= int64(len(message)) || tunnel.ResponseSize <= int64(len(message)) || tunnel.Duration <= 0 {
				t.Fatalf("bad tunnel: %+v", tunnel)
			}
		})
	}
}

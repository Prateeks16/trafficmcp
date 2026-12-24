package engine

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/hosts"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/secrets"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// replay is a request that we send through our own proxy, like any program that
// uses it. So it gets captured, and rules apply to it. It comes from an agent, or
// from the user, who can write one in the web UI.
type replay struct {
	mark store.Replay
	id   chan uint64     // gets the ID of the new session
	over context.Context // ends when nobody waits for the answer any more
}

func (r *replay) stored(id uint64) {
	select {
	case r.id <- id:
	default: // there is an ID already
	}
}

// sentKey is the key of the *replay in the context of its request.
type sentKey struct{}

// noteReplay finds out whether a request is a replay, by the connection it came
// over. So there is no need for a header that a server could see.
//
// From then on, the context of the request has the answer. The proxy can hold a
// request much longer than Replay waits for it, and it must stay a replay until
// it is stored. It also ends together with Replay: if a large body is still under
// way, nobody would notice that the connection is closed.
func (c *capture) noteReplay(f *proxy.Flow) {
	found, ok := c.replays.Load(f.ConnContext.ClientConn.Conn.RemoteAddr().String())
	if !ok {
		return
	}
	sent, raw := found.(*replay), f.Request.Raw()
	ctx, cancel := context.WithCancel(context.WithValue(raw.Context(), sentKey{}, sent))
	context.AfterFunc(sent.over, cancel)
	*raw = *raw.WithContext(ctx)
}

// replayOf returns what noteReplay has found, or nil.
func (c *capture) replayOf(f *proxy.Flow) *replay {
	sent, _ := f.Request.Raw().Context().Value(sentKey{}).(*replay)
	return sent
}

// isAgents reports whether an agent has sent this request.
func (c *capture) isAgents(f *proxy.Flow) bool {
	sent := c.replayOf(f)
	return sent != nil && !sent.mark.ByUser
}

// secrets are those that the owner of a rule must not find out from this flow.
// The user can see everything.
func (c *capture) secrets(f *proxy.Flow, rule *rules.Active) *redact.Secrets {
	if rule.By != rules.Agent {
		return nil
	}
	if sent := c.replayOf(f); sent != nil {
		return sent.mark.Secrets
	}
	return secrets.Of(store.Session{
		URL: f.Request.URL.String(), RequestHeader: f.Request.Header,
		RequestBody: f.Request.Body, RequestSize: int64(len(f.Request.Body)),
	}, c.rules.Mask())
}

// hideFromAgent adds to the secrets of a replay. Rules of the user can put new
// ones into it, such as a key in a header, and the server can repeat them too.
func (c *capture) hideFromAgent(f *proxy.Flow, found []string) {
	sent := c.replayOf(f)
	if sent == nil {
		return
	}
	known := sent.mark.Secrets.Texts() // sorted
	isKnown := func(secret string) bool { _, ok := slices.BinarySearch(known, secret); return ok }
	if found = slices.DeleteFunc(found, isKnown); len(found) > 0 {
		sent.mark.Secrets = redact.NewSecrets(slices.Concat(known, found))
	}
}

// storeLimit is how long a finished exchange can take to get into the store.
const storeLimit = 5 * time.Second

// Replay sends a request through the proxy, waits for the end of the answer, and
// returns the ID of the new session. It does not follow redirects. When ctx
// ends, the session has what has arrived until then.
func (e *Engine) Replay(ctx context.Context, request *http.Request, mark store.Replay) (uint64, error) {
	select {
	case <-e.serving:
	case <-ctx.Done():
		return 0, fmt.Errorf("the proxy did not start in time: %w", ctx.Err())
	}
	if request.URL.Scheme == "https" && e.tunnels.passes(request.URL.Host) != "" {
		return 0, fmt.Errorf("connections to %s pass through without decryption, so the request could not be captured", hosts.Name(request.URL.Host))
	}

	// Know the connection before anything is sent over it.
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", e.address.String())
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	over, end := context.WithCancel(context.Background())
	defer end()
	sent := &replay{mark: mark, id: make(chan uint64, 1), over: over}
	own := conn.LocalAddr().String()
	e.replays.Store(own, sent)
	defer e.replays.Delete(own)

	client := e.replayClient(conn)
	response, err := client.Do(request.WithContext(ctx))
	if err == nil {
		_, err = io.Copy(io.Discard, response.Body) // the store has it
		response.Body.Close()
	}
	if err != nil {
		end()
	}
	select {
	case id := <-sent.id:
		return id, nil
	case <-time.After(storeLimit):
		if err == nil {
			err = errors.New("the answer is too large for the store")
		}
		return 0, fmt.Errorf("the request was not captured: %w", err)
	}
}

// replayClient returns a client that sends one request to the proxy, over conn.
func (e *Engine) replayClient(conn net.Conn) *http.Client {
	roots := x509.NewCertPool()
	roots.AddCert(e.ca.GetRootCA()) // and no other: it must be our proxy that answers
	return &http.Client{
		Transport: &http.Transport{
			Proxy:              http.ProxyURL(&url.URL{Scheme: "http", Host: conn.RemoteAddr().String()}),
			DialContext:        func(context.Context, string, string) (net.Conn, error) { return conn, nil },
			TLSClientConfig:    &tls.Config{RootCAs: roots},
			DisableCompression: true, // send the headers as they are
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

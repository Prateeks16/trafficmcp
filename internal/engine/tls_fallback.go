package engine

import (
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"
	"github.com/sirupsen/logrus"

	"github.com/Prateeks16/trafficmcp/internal/hosts"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// v1.9.6 logs client TLS errors after closing the connection. Keep the pending
// CONNECT until the flow ends, after the log call. The upstream TLS hook tells
// us which side failed without giving up upstream ALPN negotiation.
type handshake struct {
	flow     *proxy.Flow
	tunnels  *tunnels
	host     string
	upstream atomic.Bool
	failed   atomic.Bool
}

var (
	handshakeHook sync.Once
	handshakes    sync.Map // keyed by the connected client's address
)

func (t *tunnels) Requestheaders(f *proxy.Flow) {
	if f.Request.Method != http.MethodConnect {
		// A request read over TLS proves success even if the CONNECT handler
		// is still returning from handing off the connection.
		if f.ConnContext.ClientConn.Tls && f.ConnContext.ServerConn != nil {
			t.markVerified(hosts.Name(f.ConnContext.ServerConn.Address))
		}
		return
	}
	handshakeHook.Do(func() { logrus.AddHook(tlsFailures{}) })
	address := f.ConnContext.ClientConn.Conn.RemoteAddr().String()
	pending := &handshake{flow: f, tunnels: t, host: hosts.Name(f.Request.URL.Host)}
	handshakes.Store(address, pending)
	go func() {
		<-f.Done()
		// After upstream TLS succeeds, this handler returns only after it
		// hands off a successful client connection or logs a client error.
		// With a late connection to the server, there is only the client's side.
		ready := pending.upstream.Load() || (dialsLate(f.ConnContext) && f.ConnContext.ClientConn.Tls)
		if ready && !pending.failed.Load() {
			t.markVerified(pending.host)
		}
		handshakes.CompareAndDelete(address, pending)
	}()
}

func (t *tunnels) TlsEstablishedServer(c *proxy.ConnContext) {
	if pending, ok := handshakes.Load(c.ClientConn.Conn.RemoteAddr().String()); ok {
		pending.(*handshake).upstream.Store(true)
	}
}

type tlsFailures struct{}

func (tlsFailures) Levels() []logrus.Level { return []logrus.Level{logrus.ErrorLevel} }

func (tlsFailures) Fire(entry *logrus.Entry) error {
	late := entry.Data["in"] == "Proxy.attacker.httpsLazyAttack" // see late_dial.go
	if !late && entry.Data["in"] != "Proxy.attacker.httpsTlsDial" {
		return nil
	}
	value, ok := handshakes.Load(entry.Data["host"])
	if !ok || !(late || value.(*handshake).upstream.Load()) {
		return nil
	}
	pending := value.(*handshake)
	pending.failed.Store(true)
	if pending.host == "" || (entry.Message != "EOF" && !strings.HasPrefix(entry.Message, "remote error: tls: ")) {
		return nil
	}
	f := pending.flow
	if !late { // a rule is for this host, and it could not work in a passthrough
		pending.tunnels.considerFallback(pending.host)
	}
	action := "rejected"
	if entry.Message == "EOF" {
		action = "closed during"
	}
	detail := "client " + action + " the TLS handshake (it may not trust the trafficmcp CA, or it pins the server certificate): " + entry.Message
	s := store.Session{
		Start: f.StartTime, Duration: time.Since(f.StartTime), Method: http.MethodConnect,
		URL: f.Request.URL.Host, Proto: f.Request.Proto, Error: detail,
		Sender: pending.tunnels.programs.of(f.ConnContext.ClientConn),
	}
	pending.tunnels.store.Add(s)
	return nil
}

func (t *tunnels) markVerified(host string) {
	if host == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.verified[host] = true
	delete(t.autoUntil, host)
}

const autoPassthroughTTL = 5 * time.Minute

func (t *tunnels) considerFallback(host string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case t.verified[host]:
		logrus.Warnf("This client may not trust the trafficmcp CA for %s. Decryption stays enabled because this host already worked. Use -passthrough to tunnel it.", host)
	case t.noAuto:
		logrus.Warnf("This client may not trust the trafficmcp CA for %s. Automatic passthrough is disabled. Use -passthrough to tunnel it.", host)
	default:
		now := t.now()
		if !now.Before(t.autoUntil[host]) {
			t.autoUntil[host] = now.Add(autoPassthroughTTL)
			logrus.Warnf("Client TLS handshake failed for %s. New connections will pass through for five minutes.", host)
		}
	}
}

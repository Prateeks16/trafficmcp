package engine

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync"
	"time"
	"unsafe"

	"github.com/lqqyt2423/go-mitmproxy/proxy"
)

// keepIdlePerServer is how many idle connections to one server the proxy
// keeps for the next requests. Go's default is 2, so with more requests in
// flight than that, most connections are closed after one use and a new one
// is opened for the next request. That costs time and, under load, uses up
// the machine's free ports.
const keepIdlePerServer = 64

// tuneSharedClient raises the idle connection limits of go-mitmproxy's shared
// HTTP client, which carries all plain HTTP (see capture.Requestheaders), and
// sends it through the upstream proxy if there is one. What agents cause goes
// over connections of its own, see guard.
func tuneSharedClient(p *proxy.Proxy, u *upstream, g *guard) error {
	client, transport, err := sharedClient(p)
	if err != nil {
		return err
	}
	transport.MaxIdleConnsPerHost = keepIdlePerServer
	transport.IdleConnTimeout = 90 * time.Second // as in http.DefaultTransport
	if u.proxy != nil {
		useUpstream(transport, u)
	}
	guarded := transport.Clone()
	guarded.DialContext = g.dial
	shared := &sharedTransport{everybody: transport, guarded: guarded, guard: g}
	if u.proxy != nil {
		shared.everybody = &upstreamTransport{Transport: transport, upstream: u}
		shared.guarded = &upstreamTransport{Transport: guarded, upstream: u}
	}
	client.Transport = shared
	return nil
}

func sharedClient(p *proxy.Proxy) (*http.Client, *http.Transport, error) {
	client, err := attackerField[*http.Client](p, "client")
	if err != nil {
		return nil, nil, err
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		return nil, nil, errors.New("go-mitmproxy's shared client has no *http.Transport")
	}
	return client, transport, nil
}

// attackerField returns the field with this name of Proxy.attacker, the part of
// go-mitmproxy that sends requests to servers.
func attackerField[T any](p *proxy.Proxy, name string) (value T, err error) {
	attacker := reflect.ValueOf(p).Elem().FieldByName("attacker")
	if attacker.Kind() != reflect.Pointer || attacker.IsNil() {
		return value, errors.New("go-mitmproxy has no Proxy.attacker")
	}
	field, err := hiddenField[T](attacker.Elem(), name)
	if err != nil {
		return value, err
	}
	if reflect.ValueOf(field).Elem().IsZero() {
		return value, fmt.Errorf("go-mitmproxy has not set attacker.%s", name)
	}
	return *field, nil
}

// hiddenField returns the address of a field that go-mitmproxy does not expose.
// Tests fail if a new version of go-mitmproxy moves a field that we need.
func hiddenField[T any](structure reflect.Value, name string) (*T, error) {
	field := structure.FieldByName(name)
	if !field.IsValid() || field.Type() != reflect.TypeFor[T]() {
		return nil, fmt.Errorf("go-mitmproxy has no %v.%s of type %v", structure.Type(), name, reflect.TypeFor[T]())
	}
	// An unexported field can be read only through its address.
	return (*T)(unsafe.Pointer(field.UnsafeAddr())), nil
}

// keepOpen stops go-mitmproxy from hanging up on this client. It does that when
// the server closes the connection of the client's earlier requests, unless a
// request is running. So this counts one more as running, and never ends it.
func keepOpen(c *proxy.ConnContext) error {
	structure := reflect.ValueOf(c).Elem()
	lock, err := hiddenField[sync.Mutex](structure, "reqMu")
	if err != nil {
		return err
	}
	running, err := hiddenField[int](structure, "inflight")
	if err != nil {
		return err
	}
	lock.Lock()
	defer lock.Unlock()
	*running++
	return nil
}

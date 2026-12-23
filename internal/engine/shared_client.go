package engine

import (
	"errors"
	"net/http"
	"reflect"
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
// HTTP client, which carries all plain HTTP (see capture.Requestheaders).
// go-mitmproxy does not expose that client, so this reaches it through its
// unexported fields. TestSharedClientIsTuned fails if a new version of
// go-mitmproxy moves them.
func tuneSharedClient(p *proxy.Proxy) error {
	transport, err := sharedTransport(p)
	if err != nil {
		return err
	}
	transport.MaxIdleConnsPerHost = keepIdlePerServer
	transport.IdleConnTimeout = 90 * time.Second // as in http.DefaultTransport
	return nil
}

// sharedTransport returns the transport of go-mitmproxy's shared client:
// Proxy.attacker.client.Transport.
func sharedTransport(p *proxy.Proxy) (*http.Transport, error) {
	attacker := reflect.ValueOf(p).Elem().FieldByName("attacker")
	if attacker.Kind() != reflect.Pointer || attacker.IsNil() {
		return nil, errors.New("go-mitmproxy has no Proxy.attacker")
	}
	field := attacker.Elem().FieldByName("client")
	if !field.IsValid() || field.Type() != reflect.TypeFor[*http.Client]() {
		return nil, errors.New("go-mitmproxy has no attacker.client of type *http.Client")
	}
	// An unexported field can be read only through its address.
	client := *(**http.Client)(unsafe.Pointer(field.UnsafeAddr()))
	if client == nil {
		return nil, errors.New("go-mitmproxy's attacker.client is nil")
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		return nil, errors.New("go-mitmproxy's shared client has no *http.Transport")
	}
	return transport, nil
}

package engine

import (
	"cmp"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

// capture is the go-mitmproxy addon that fills the store. go-mitmproxy calls
// its methods while it handles a request (a "flow"). Each flow ends in exactly
// one of these ways, and that is where it gets stored:
//
//   - Response: the response is complete. The client does not have it yet, so
//     a client that has its answer will also find the exchange in the store.
//   - StreamResponseModifier: the body is passed on piece by piece, because it
//     is large or an event stream. Stored a moment after the last piece.
//   - RequestError or HTTPConnectError: it failed.
type capture struct {
	proxy.BaseAddon // supplies the hooks we do not need
	store           *store.Store
	upstream        *upstream
	open            *atomic.Int64 // see Engine.Settle

	// uploads holds the *bodyRecorder of each streamed request body by flow ID,
	// from the moment it is sent until the flow is stored.
	uploads   sync.Map
	headersAt sync.Map
}

func (c *capture) Requestheaders(f *proxy.Flow) {
	c.open.Add(1)
	go func() {
		<-f.Done()
		c.open.Add(-1)
	}()
	f.Stream = f.Request.Raw().ContentLength > store.SpillThreshold
	if !f.ConnContext.ClientConn.Tls {
		// For plain HTTP, go-mitmproxy keeps one server connection per client
		// connection and sends every request of that client over it, without
		// comparing hosts. Clients keep their proxy connection open between
		// requests, so the next one can be for another server. And when that
		// server goes away, go-mitmproxy stops reading from the client, which
		// fails the client's next request. Its shared client keeps a pool of
		// connections per server instead, like any other HTTP client.
		// (Decrypted HTTPS runs inside a CONNECT tunnel to one server, so it
		// is not affected.)
		f.UseSeparateClient = true
	}
}

func (c *capture) Responseheaders(f *proxy.Flow) {
	if f.Request.Method == http.MethodConnect {
		return
	}
	c.headersAt.Store(f.Id, time.Now())
	length, _ := strconv.ParseInt(f.Response.Header.Get("Content-Length"), 10, 64)
	f.Stream = f.Stream || length > store.SpillThreshold
}

// Response runs when a response has been read completely.
func (c *capture) Response(f *proxy.Flow) {
	c.add(f, c.newSession(f))
}

// RequestError runs when an exchange fails. That can be halfway through the
// response body, so there may be a status even though it failed.
func (c *capture) RequestError(f *proxy.Flow, err error) {
	s := c.newSession(f)
	s.Error = err.Error()
	c.add(f, s)
}

// HTTPConnectError runs when the server for an HTTPS request cannot be reached.
// The client has not sent the real request yet, so all we know is the host.
func (c *capture) HTTPConnectError(f *proxy.Flow, err error) {
	s := c.newSession(f)
	s.URL = f.Request.URL.Host // a CONNECT request names only "host:port"
	s.Error = err.Error()
	c.add(f, s)
}

// StreamRequestModifier lets us read along with a request body.
func (c *capture) StreamRequestModifier(f *proxy.Flow, body io.Reader) io.Reader {
	// This runs for every request. A body that is not streamed is already
	// complete in f.Request.Body, and wrapping it would hide its length.
	if !f.Stream {
		return body
	}
	upload := &bodyRecorder{source: body, kept: c.store.Record()}
	c.uploads.Store(f.Id, upload)
	return upload
}

// StreamResponseModifier lets us read along with a response body.
func (c *capture) StreamResponseModifier(f *proxy.Flow, body io.Reader) io.Reader {
	if !f.Stream {
		return body // Response has already stored this flow
	}
	download := &bodyRecorder{source: body, kept: c.store.Record()}
	c.open.Add(1) // the flow is done a moment before it is stored
	go func() {
		defer c.open.Add(-1)
		// Wait for the flow, not for the end of the body: if the client
		// disconnects, nobody reads the body to its end.
		<-f.Done()
		s := c.newSession(f)
		download.finish(&s, false)
		s.Error = download.failure()
		c.add(f, s)
	}()
	return download
}

func (c *capture) SSEMessage(f *proxy.Flow) {
	// The addon already records the response bytes. Release the library's
	// extra copy of each parsed event while the stream is still open.
	f.SSE.Events = nil
}

// AccessProxyServer answers requests sent to the proxy as if it were a website.
func (c *capture) AccessProxyServer(_ *http.Request, w http.ResponseWriter) {
	http.Error(w, "This is the trafficmcp proxy. Set it as the HTTP proxy of your client.", http.StatusBadRequest)
}

// add puts the session into the store, with its streamed upload if it had one.
func (c *capture) add(f *proxy.Flow, s store.Session) {
	if upload, ok := c.uploads.LoadAndDelete(f.Id); ok {
		upload.(*bodyRecorder).finish(&s, true)
	}
	if at, found := c.headersAt.LoadAndDelete(f.Id); found {
		s.Receive = max(0, s.Start.Add(s.Duration).Sub(at.(time.Time)))
	}
	c.store.Add(s)
}

// newSession copies what the flow knows so far. The headers are cloned because
// the proxy still uses them after the session is in the store.
func (c *capture) newSession(f *proxy.Flow) store.Session {
	s := store.Session{
		Start:         f.StartTime,
		Duration:      time.Since(f.StartTime),
		Method:        f.Request.Method,
		URL:           f.Request.URL.String(),
		Proto:         f.Request.Proto,
		RequestHeader: f.Request.Header.Clone(),
		RequestBody:   f.Request.Body,
		RequestSize:   int64(len(f.Request.Body)),
		Decrypted:     f.ConnContext.ClientConn.Tls,
	}
	s.Connection = f.ConnContext.ClientConn.Id.String()
	direct := !f.UseSeparateClient && !c.upstream.uses(f.Request.URL.Host)
	if server := f.ConnContext.ServerConn; direct && server != nil && server.Conn != nil {
		s.ServerIP, _, _ = net.SplitHostPort(server.Conn.RemoteAddr().String())
	} else if ip := net.ParseIP(f.Request.URL.Hostname()); ip != nil {
		// The shared client does not say which address it connected to, and an
		// upstream proxy does not either. But a URL that names an IP address
		// leaves no choice.
		s.ServerIP = ip.String()
	}
	if f.Response != nil { // nil if the server never answered
		s.Status = f.Response.StatusCode
		s.ResponseHeader = f.Response.Header.Clone()
		s.ResponseBody = f.Response.Body
		s.ResponseSize = int64(len(f.Response.Body))
	}
	return s
}

// bodyRecorder passes a body through unchanged and records the bytes read.
type bodyRecorder struct {
	source io.Reader

	// The HTTP client may still be sending the request body when the response
	// is already here, so reading and recording can happen at the same time.
	mu       sync.Mutex
	kept     *store.Recording
	finished bool
	size     int64
	err      error // what ended the body: io.EOF if it is complete
}

func (r *bodyRecorder) Read(p []byte) (int, error) {
	// Not under the lock, because this can wait a long time for the network.
	n, err := r.source.Read(p)

	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.finished {
		r.kept.Write(p[:n])
		r.size += int64(n)
		r.err = cmp.Or(r.err, err)
	}
	return n, err
}

func (r *bodyRecorder) finish(s *store.Session, request bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finished = true // the transport can still be reading a rejected upload
	r.kept.Finish(s, request)
	if request {
		s.RequestSize = r.size
	} else {
		s.ResponseSize = r.size
	}
}

// failure says why the body is incomplete, or returns "" if it is complete.
func (r *bodyRecorder) failure() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch r.err {
	case io.EOF:
		return ""
	case nil:
		return "client disconnected before the end of the response"
	default:
		return r.err.Error()
	}
}

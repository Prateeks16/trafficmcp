package engine

import (
	"cmp"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/network"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// capture is the go-mitmproxy addon that fills the store. go-mitmproxy calls
// its methods while it handles a request (a "flow"). Each flow ends in exactly
// one of these ways, and that is where it gets stored:
//
//   - Response: the response is complete. The client does not have it yet, so
//     a client that has its answer will also find the exchange in the store.
//   - StreamResponseModifier: the body is passed on piece by piece, because it
//     is large or an event stream, or the simulated network is slow. Stored a
//     moment after the last piece, so a client can have its answer before that.
//   - RequestError or HTTPConnectError: it failed.
//   - Requestheaders: a rule has answered it, see rules.go.
//   - Any of these: the user has dropped it at a breakpoint, see pause.go. One
//     that waits is in the store before, and add completes it.
type capture struct {
	proxy.BaseAddon // supplies the hooks we do not need
	store           *store.Store
	upstream        *upstream
	open            *atomic.Int64 // see Engine.Settle

	// uploads holds the *bodyRecorder of each streamed request body by flow ID,
	// from the moment it is sent until the flow is stored.
	uploads   sync.Map
	headersAt sync.Map

	otherServers sync.Map // by flow ID, see noteOtherServer

	rules     *rules.Set
	ruled     sync.Map                       // the *ruled of each flow that a rule has matched, by flow ID
	inTunnels http.Handler                   // for the requests in tunnels, see serveOpenTunnel
	tunnelTo  func(*proxy.ClientConn) string // the address that a client has asked for with CONNECT
	replays   *sync.Map                      // the *replay of each connection that has one, by client address

	programs    *programs
	breakpoints *breakpoints.List

	network   *network.Network
	slowdowns sync.Map // the *slowdown of each flow that has one, by flow ID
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
	c.noteReplay(f)
	if f.Request.Method == http.MethodConnect {
		c.dialLate(f)
		return
	}
	c.slowRequest(f)
	c.noteOtherServer(f)
	if _, other := c.otherServers.Load(f.Id); !other && serverOf(f) != nil && serverOf(f).gone.Load() {
		f.UseSeparateClient = true
	}
	isReplay := c.replayOf(f) != nil
	switch {
	case c.isAgents(f):
		sendGuarded(f, forAgent)
	case isReplay:
		sendGuarded(f, forUser)
	}
	answering := c.applyRules(f)
	c.pauseRequest(f)
	if answering != nil && f.Response == nil { // else the user has answered it
		r := c.ruledFlow(f)
		made := answering.Answer(f.Request.Method)
		r.use(answering, made.Note)
		c.answer(f, r, made)
	}
	c.showGoingOn(f)
	markForLoopback(f)
	if isReplay {
		mask := c.rules.Mask()
		c.hideFromAgent(f, slices.Concat(mask.SecretsInHeaders(f.Request.Header), mask.SecretsInURL(f.Request.URL.String())))
	}
}

// Request runs when a request body has been read completely.
func (c *capture) Request(f *proxy.Flow) {
	c.changeRequestBody(f)
}

func (c *capture) Responseheaders(f *proxy.Flow) {
	if f.Request.Method == http.MethodConnect {
		if dialsLate(f.ConnContext) {
			c.serveOpenTunnel(f)
		}
		return
	}
	c.headersAt.Store(f.Id, time.Now())
	if f.Request.Method == http.MethodHead && f.Request.Raw().Method != http.MethodHead {
		// The user has made a HEAD of it, but the client waits for a body as long
		// as this says.
		f.Response.Header.Set("Content-Length", "0")
	}
	length, _ := strconv.ParseInt(f.Response.Header.Get("Content-Length"), 10, 64)
	f.Stream = f.Stream || length > store.SpillThreshold
	c.changeResponseHead(f)
	c.slowResponse(f)
}

// Response runs when a response has been read completely.
func (c *capture) Response(f *proxy.Flow) {
	c.changeResponseBody(f)
	c.pauseResponse(f)
	c.slowBody(f, f.Response.Body)
	s := c.newSession(f)
	c.spillResponse(&s) // the user can have made it longer
	c.add(f, s)
}

// RequestError runs when an exchange fails. That can be halfway through the
// response body, so there may be a status even though it failed.
func (c *capture) RequestError(f *proxy.Flow, err error) {
	s := c.newSession(f)
	s.Error = err.Error()
	c.add(f, s)
	forgetServer(f.ConnContext)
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
	// Go adds its own User-Agent if there is none. An empty one stops that, so the
	// server gets what the store has.
	if len(f.Request.Header.Values("User-Agent")) == 0 {
		f.Request.Header["User-Agent"] = []string{""}
	}
	// This runs for every request. A body that is not streamed is already
	// complete in f.Request.Body, and wrapping it would hide its length.
	ctx := f.Request.Raw().Context()
	if !f.Stream {
		if c.isSlow(f) {
			if err := c.slowdownOf(f).transfer(ctx, network.Up, len(f.Request.Body)); err != nil {
				c.drop(f, err.Error())
			}
		}
		return body
	}
	c.noteStreamedRequest(f)
	upload := &bodyRecorder{source: c.slowdownOf(f).reader(ctx, network.Up, body), kept: c.store.Record()}
	c.uploads.Store(f.Id, upload)
	return upload
}

// StreamResponseModifier lets us read along with a response body.
func (c *capture) StreamResponseModifier(f *proxy.Flow, body io.Reader) io.Reader {
	if !f.Stream {
		return body // Response has already stored this flow
	}
	keepClient(f)
	c.noteStreamedResponse(f)
	c.pauseResponse(f) // only its head, which the client does not have yet
	c.showGoingOn(f)
	slow := c.slowdownOf(f).reader(f.Request.Raw().Context(), network.Down, body)
	download := &bodyRecorder{source: slow, kept: c.store.Record()}
	if r := c.ruledFlow(f); isEventStream(f.Response.Header) && (r == nil || r.paused.about.Waited == 0) {
		download.start = f.StartTime // after a wait, the times would say nothing about the server
	}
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
	return &lastReader{flow: f, body: download}
}

func (c *capture) SSEMessage(f *proxy.Flow) {
	// The addon already records the response bytes. Release the library's
	// extra copy of each parsed event while the stream is still open.
	f.SSE.Events = nil
}

// AccessProxyServer answers requests sent to the proxy as if it were a website.
func (c *capture) AccessProxyServer(r *http.Request, w http.ResponseWriter) {
	if r.Header.Get(loopback.AgentHeader) != "" {
		http.Error(w, "agents cannot use trafficmcp itself", http.StatusForbidden)
		return
	}
	http.Error(w, "This is the trafficmcp proxy. Set it as the HTTP proxy of your client.", http.StatusBadRequest)
}

// add puts the session into the store, with its streamed upload if it had one.
func (c *capture) add(f *proxy.Flow, s store.Session) {
	if upload, ok := c.uploads.LoadAndDelete(f.Id); ok {
		upload.(*bodyRecorder).finish(&s, true)
	}
	var waiting paused
	if r := c.ruledFlow(f); r != nil {
		waiting = r.paused
	}
	if at, found := c.headersAt.LoadAndDelete(f.Id); found {
		// Duration leaves out the waits, but the headers came after the first one.
		s.Receive = max(0, s.Start.Add(s.Duration+waiting.before).Sub(at.(time.Time)))
	}
	c.ruled.Delete(f.Id)
	c.otherServers.Delete(f.Id)
	c.slowdowns.Delete(f.Id)
	c.markReplay(f, &s)
	id := waiting.id
	if id != 0 {
		about := *s.Breakpoint
		about.Open = false
		s.Breakpoint = &about
	}
	if id == 0 || !c.store.Replace(id, s) { // it can be gone, if the store was full
		id = c.store.Add(s)
	}
	if waiting.id != 0 {
		c.breakpoints.Finish(waiting.id) // after the store, so nobody reads the old one
	}
	if sent := c.replayOf(f); sent != nil {
		sent.stored(id)
	}
}

// markReplay writes into the session who has sent it, if it was no program.
func (c *capture) markReplay(f *proxy.Flow, s *store.Session) {
	if sent := c.replayOf(f); sent != nil {
		mark := sent.mark
		s.Replay = &mark
		name := store.ProcessReplay
		if mark.ByUser {
			name = store.ProcessComposer
		}
		s.Sender = store.KnownSender(store.Process{Name: name})
	}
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
		Sender:        c.programs.of(f.ConnContext.ClientConn),
	}
	if s.RequestHeader.Get("User-Agent") == "" {
		s.RequestHeader.Del("User-Agent") // not sent, see StreamRequestModifier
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
	r := c.ruledFlow(f)
	if r != nil {
		r.describe(&s)
	}
	if c.isSlow(f) {
		c.slowdownOf(f).describe(&s)
	}
	if other, found := c.otherServers.Load(f.Id); found && (r == nil || !r.redirected) {
		s.Server = other.(string)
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

	// start is when the exchange began. If it is set, the first pieces are timed:
	// an event stream says a lot by when it comes.
	start    time.Time
	arrivals []store.Arrival
}

// maxArrivals is how many pieces of a stream are timed. A model sends a few events
// about its reply before the first word of it.
const maxArrivals = 32

func (r *bodyRecorder) Read(p []byte) (int, error) {
	// Not under the lock, because this can wait a long time for the network.
	n, err := r.source.Read(p)

	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.finished {
		r.kept.Write(p[:n])
		r.size += int64(n)
		if n > 0 && !r.start.IsZero() && len(r.arrivals) < maxArrivals {
			r.arrivals = append(r.arrivals, store.Arrival{End: r.size, After: time.Since(r.start)})
		}
		r.err = cmp.Or(r.err, err)
	}
	return n, err
}

func (r *bodyRecorder) sizeNow() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.size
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
		s.Arrivals = r.arrivals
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

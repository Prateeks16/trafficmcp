package engine

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/breakpoints"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// This file stops exchanges at breakpoints, which are rules with a pause. The
// goroutine that handles the request just waits, so nothing else is held up: with
// HTTP/2, every request of a connection has its own.
//
// The exchange is in the store as soon as it waits, so that everybody can see it.
// From then on its session gets replaced, and add does that for the last time.

// paused is what a flow remembers about its waits.
type paused struct {
	id     uint64 // of the session in the store, or 0 if it has not waited yet
	about  store.Breakpoint
	before time.Duration // how much of the waiting was before the response came
}

// pausing returns the topmost rule that stops this part of an exchange, or nil.
func (r *ruled) pausing(part string, status int) *rules.Active {
	for _, rule := range r.matched {
		if stops(rule, part, status) {
			return rule
		}
	}
	return nil
}

// stops reports whether a rule that matches a request stops this part of the
// exchange. A request has no status.
func stops(rule *rules.Active, part string, status int) bool {
	return rule.PausesAt(part) && (part == breakpoints.Request || rule.MatchesStatus(status))
}

// pauseRequest lets a request wait right before it goes to the server, or before
// a rule answers it. If the user answers it, f.Response is set.
func (c *capture) pauseRequest(f *proxy.Flow) {
	r := c.ruledFlow(f)
	if r == nil {
		return
	}
	rule := r.pausing(breakpoints.Request, 0)
	if rule == nil {
		return
	}
	if c.rules.Reserved(f.Request.URL) {
		// Our own page would stop too, and with it the only way to go on.
		r.use(rule, notPaused("this is a request to trafficmcp itself"))
		return
	}
	if err := c.readRequestBody(f, r); err != nil {
		return // go-mitmproxy gets the same error when it reads the body
	}
	if _, found := c.otherServers.Load(f.Id); !found {
		// The connection that the tunnel has to the server may not survive a long
		// wait. The shared client makes a new one if it has to.
		f.UseSeparateClient = true
	}
	now := breakpoints.Message{
		Method: f.Request.Method, URL: f.Request.URL, Header: f.Request.Header, Body: f.Request.Body, Streams: f.Stream,
	}
	decision := c.pause(f, r, rule, breakpoints.Request, now)
	switch decision.Action {
	case breakpoints.Edit:
		c.editRequest(f, r, decision.Message)
	case breakpoints.Answer:
		c.answerByHand(f, r, decision.Message)
	case breakpoints.Drop:
		c.drop(f, decision.Reason)
	}
}

// pauseResponse lets a response wait right before the client gets it.
func (c *capture) pauseResponse(f *proxy.Flow) {
	r := c.ruledFlow(f)
	if r == nil {
		return
	}
	rule := r.pausing(breakpoints.Response, f.Response.StatusCode)
	if rule == nil || c.rules.Reserved(f.Request.URL) {
		return
	}
	now := breakpoints.Message{Status: f.Response.StatusCode, Header: f.Response.Header, Body: f.Response.Body, Streams: f.Stream}
	decision := c.pause(f, r, rule, breakpoints.Response, now)
	switch decision.Action {
	case breakpoints.Edit:
		editResponse(f, r, decision.Message)
	case breakpoints.Drop:
		c.drop(f, decision.Reason)
	}
}

func notPaused(why string) string { return "it did not pause: " + why }

// pause waits until somebody or something decides what happens to a message.
func (c *capture) pause(f *proxy.Flow, r *ruled, rule *rules.Active, part string, now breakpoints.Message) breakpoints.Decision {
	goOn := breakpoints.Decision{Action: breakpoints.Continue}
	byAgent := c.isAgents(f)
	if err := c.breakpoints.Enter(byAgent); err != nil {
		r.use(rule, notPaused(err.Error()))
		return goOn
	}
	defer c.breakpoints.Leave(byAgent)
	if server := serverOf(f); server != nil {
		server.waited.Store(true)
	}

	r.use(rule, "")
	r.paused.about.Waits, r.paused.about.Open = part, true
	c.hideRequest(f) // before anybody can see it
	c.showProgress(f, r)
	if r.paused.id == 0 {
		return goOn // the store is closed, so trafficmcp ends
	}
	started := time.Now()
	now.Header = now.Header.Clone() // the page reads it while the proxy goes on
	decided := c.breakpoints.Wait(breakpoints.Waiting{
		ID: r.paused.id, Part: part, Rule: rule.Name, Until: started.Add(rule.Actions.Pause.Limit()), Message: now,
	})
	stillPauses := func() bool { return c.stillPauses(r, part, now.Status) }
	decision := c.waitFor(f.Request.Raw().Context(), r, part, stillPauses, rule.Actions.Pause.Limit(), decided)

	waited := time.Since(started)
	r.paused.about.Waits = ""
	r.paused.about.Waited += waited
	if part == breakpoints.Request {
		r.paused.before += waited
	}
	if decision.Reason != "" && decision.Action != breakpoints.Drop {
		r.use(rule, decision.Reason)
	}
	return decision
}

// waitFor returns the decision of the user, or what ends the wait before that.
func (c *capture) waitFor(ctx context.Context, r *ruled, part string, stillPauses func() bool, limit time.Duration, decided <-chan breakpoints.Decision) breakpoints.Decision {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		_, _, rulesChanged := c.rules.Changes()
		if !stillPauses() {
			return c.settle(r, part, decided, breakpoints.Continue, "it was turned off while something waited, which went on unchanged")
		}
		select {
		case decision := <-decided:
			return decision
		case <-rulesChanged:
		case <-timer.C:
			return c.settle(r, part, decided, breakpoints.Continue, fmt.Sprintf("nobody continued the %s within %v, so it went on unchanged", part, limit))
		case <-ctx.Done():
			return c.settle(r, part, decided, breakpoints.Drop, "client disconnected while the "+part+" waited at a breakpoint")
		case <-c.breakpoints.Closed():
			return c.settle(r, part, decided, breakpoints.Drop, "trafficmcp ended while the "+part+" waited at a breakpoint")
		}
	}
}

// settle ends a wait without the user. If the user was faster by a moment, their
// decision counts, because the page has already said so.
func (c *capture) settle(r *ruled, part string, decided <-chan breakpoints.Decision, action breakpoints.Action, reason string) breakpoints.Decision {
	c.breakpoints.Decide(r.paused.id, part, breakpoints.Decision{Action: action, Reason: reason})
	return <-decided
}

// stillPauses reports whether any rule that stops this exchange is still on.
func (c *capture) stillPauses(r *ruled, part string, status int) bool {
	return slices.ContainsFunc(r.matched, func(rule *rules.Active) bool {
		now, found := c.rules.Get(rule.ID)
		return found && !now.Off && stops(rule, part, status) && stops(&rules.Active{Rule: now}, part, status)
	})
}

// showProgress puts what is known by now into the store.
func (c *capture) showProgress(f *proxy.Flow, r *ruled) {
	s := c.newSession(f)
	c.markReplay(f, &s)
	if upload, ok := c.uploads.Load(f.Id); ok {
		s.RequestSize = upload.(*bodyRecorder).sizeNow()
	}
	if r.paused.id == 0 {
		r.paused.id = c.store.Add(s)
	} else {
		c.store.Replace(r.paused.id, s)
	}
}

// showGoingOn does that for an exchange that has waited and is not finished.
func (c *capture) showGoingOn(f *proxy.Flow) {
	if r := c.ruledFlow(f); r != nil && r.paused.id != 0 {
		c.showProgress(f, r)
	}
}

// readRequestBody reads the body before go-mitmproxy does, and puts it back. One
// that is too large stays where it is, and streams.
func (c *capture) readRequestBody(f *proxy.Flow, r *ruled) error {
	raw := f.Request.Raw()
	if f.Stream || raw.Body == nil {
		return nil
	}
	start, err := io.ReadAll(io.LimitReader(raw.Body, store.SpillThreshold+1))
	if err != nil {
		raw.Body = rejoin(start, failingReader{err}, raw.Body)
		return err
	}
	if len(start) > store.SpillThreshold {
		raw.Body = rejoin(start, raw.Body, raw.Body)
		f.Stream = true
		return nil
	}
	f.Request.Body = start
	c.changeRequestBody(f)
	r.bodyChanged = true
	putBack(f)
	return nil
}

// putBack lets go-mitmproxy read the body that the flow has now.
func putBack(f *proxy.Flow) {
	raw := f.Request.Raw()
	raw.Body = rejoin(f.Request.Body, http.NoBody, raw.Body)
	raw.ContentLength = int64(len(f.Request.Body))
}

func rejoin(start []byte, rest io.Reader, closer io.Closer) io.ReadCloser {
	return struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(start), rest), closer}
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

// editRequest puts the version of the user in the place of the request.
func (c *capture) editRequest(f *proxy.Flow, r *ruled, edited breakpoints.Message) {
	header, body := fitEdited(f.Request.Header, f.Request.Body, edited, f.Stream)
	if edited.Method == f.Request.Method && edited.URL.String() == f.Request.URL.String() &&
		equalHeaders(header, f.Request.Header) && bytes.Equal(body, f.Request.Body) {
		return
	}
	r.paused.about.Edited = breakpoints.Request
	if edited.URL.String() != f.Request.URL.String() {
		r.askedURL = cmp.Or(r.askedURL, f.Request.URL.String())
	}
	if !sameServer(edited.URL, f.Request.URL) {
		r.redirected = true
		sendGuarded(f, forUser) // and not over the connection that the client has
	}
	f.Request.Method, f.Request.URL, f.Request.Header = edited.Method, edited.URL, header
	if !f.Stream {
		f.Request.Body = body
		putBack(f)
		if len(body) >= store.SpillThreshold {
			header.Del("Content-Length") // go-mitmproxy streams it, and that has none
		}
	}
	c.hideRequest(f) // the user can have written a key into it
}

func sameServer(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host)
}

// editResponse does the same with a response.
func editResponse(f *proxy.Flow, r *ruled, edited breakpoints.Message) {
	now := f.Response
	header, body := fitEdited(now.Header, now.Body, edited, f.Stream)
	asked := f.Request.Raw().Method // by the client; the user can have changed it since
	switch {
	case edited.Status == http.StatusNoContent || edited.Status == http.StatusNotModified:
		body = nil // these have none, and Go refuses to send one
		header.Del("Content-Length")
	case asked == http.MethodHead:
		body = nil
	case !hasBody(f.Request.Method, now.StatusCode):
		// The length was only a promise about another answer.
		header.Set("Content-Length", strconv.Itoa(len(body)))
	}
	if edited.Status == now.StatusCode && equalHeaders(header, now.Header) && bytes.Equal(body, now.Body) {
		return
	}
	if r.paused.about.Edited == "" {
		r.paused.about.Edited = breakpoints.Response
	} else {
		r.paused.about.Edited = "both"
	}
	now.StatusCode, now.Header = edited.Status, header
	if !f.Stream {
		now.Body = body
	}
}

// hasBody reports whether a response like this one can have a body.
func hasBody(method string, status int) bool {
	return method != http.MethodHead && status != http.StatusNoContent && status != http.StatusNotModified
}

// fitEdited returns the headers and the body to send. The user does not see the
// headers that belong to the connection and to the length of the body, so they
// stay, and fit the body.
func fitEdited(old http.Header, oldBody []byte, edited breakpoints.Message, streams bool) (http.Header, []byte) {
	header := edited.Header.Clone()
	if header == nil {
		header = make(http.Header)
	}
	for name, values := range old {
		if rules.IsOurs(name) {
			header[name] = slices.Clone(values)
		}
	}
	if streams {
		return header, oldBody
	}
	if !bytes.Equal(oldBody, edited.Body) {
		header.Set("Content-Length", strconv.Itoa(len(edited.Body)))
	}
	return header, edited.Body
}

func equalHeaders(a, b http.Header) bool {
	return maps.EqualFunc(a, b, func(x, y []string) bool { return slices.Equal(x, y) })
}

// answerByHand gives the client the answer that the user has written.
func (c *capture) answerByHand(f *proxy.Flow, r *ruled, edited breakpoints.Message) {
	mock := rules.Mock{Status: edited.Status, BodyBase64: edited.Body}
	for name, values := range edited.Header {
		for _, value := range values {
			mock.Headers = append(mock.Headers, rules.Header{Name: name, Value: value})
		}
	}
	made := (&rules.Active{Rule: rules.Rule{Actions: rules.Actions{Mock: &mock}}}).Answer(f.Request.Method)
	made.Kind = "manual"
	c.answer(f, r, made)
}

// drop ends the exchange without an answer, and stores it as failed. It does not
// return.
func (c *capture) drop(f *proxy.Flow, reason string) {
	s := c.newSession(f)
	s.Error = cmp.Or(reason, "dropped by the user at a breakpoint")
	c.add(f, s)
	// go-mitmproxy recovers from a panic, and would then send an empty 200. This
	// ends the goroutine, and with it the HTTP/1.1 connection, or only this one
	// request of an HTTP/2 connection. All deferred functions still run.
	runtime.Goexit()
}

// hideRequest makes sure that an agent does not learn from its replay what rules
// or the user have put into the request.
func (c *capture) hideRequest(f *proxy.Flow) {
	if c.replayOf(f) == nil {
		return
	}
	mask := c.rules.Mask()
	found := slices.Concat(mask.SecretsInHeaders(f.Request.Header), mask.SecretsInURL(f.Request.URL.String()))
	if len(f.Request.Body) > 0 {
		now := body.Decode(f.Request.Body, f.Request.Header)
		found = append(found, mask.SecretsInBody(now.Text, now.MediaType)...)
	}
	c.hideFromAgent(f, found)
}

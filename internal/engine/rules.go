package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lqqyt2423/go-mitmproxy/proxy"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/network"
	"github.com/Prateeks16/trafficmcp/internal/rules"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// ruled is what rules do to one exchange. It goes from the request to the
// response, because a rule that has matched a request is also for its response,
// even if the rules have changed in between.
type ruled struct {
	matched  []*rules.Active // from top to bottom
	uses     []ruleUse
	answer   string // see store.Session
	askedURL string
	waited   int // milliseconds, because of rules of agents

	paused      paused
	redirected  bool // to another server than the client wanted
	bodyChanged bool // changeRequestBody has run already
}

type ruleUse struct {
	id string
	store.RuleUse
}

// use remembers that a rule took part, and what it could not do.
func (r *ruled) use(rule *rules.Active, note string) {
	for i := range r.uses {
		if r.uses[i].id != rule.ID {
			continue
		}
		if note == r.uses[i].Note {
			return // such as the same about the request and the response
		}
		if note != "" && r.uses[i].Note != "" {
			note = r.uses[i].Note + "; " + note
		}
		if note != "" {
			r.uses[i].Note = note
		}
		return
	}
	r.uses = append(r.uses, ruleUse{rule.ID, store.RuleUse{Name: rule.Name, Note: note}})
}

// describe writes into the session what the rules have done.
func (r *ruled) describe(s *store.Session) {
	for _, use := range r.uses {
		s.Rules = append(s.Rules, use.RuleUse)
	}
	s.Answer, s.AskedURL = r.answer, r.askedURL
	if r.answer != "" {
		s.ServerIP = "" // the client may have a connection, but it was not used
	}
	if r.paused.about != (store.Breakpoint{}) {
		about := r.paused.about
		s.Breakpoint = &about
		s.Duration = max(0, s.Duration-about.Waited)
	}
}

// ruledFlow returns what rules do to this flow, or nil.
func (c *capture) ruledFlow(f *proxy.Flow) *ruled {
	if found, ok := c.ruled.Load(f.Id); ok {
		return found.(*ruled)
	}
	return nil
}

// applyRules runs when the head of a request is there, and its body is not. Only
// changes of the body have to wait for that, see changeRequestBody. It returns
// the rule that has to answer the request, or nil.
func (c *capture) applyRules(f *proxy.Flow) *rules.Active {
	if !c.rules.InUse() {
		return nil
	}
	matched := c.rules.Match(rules.Request{Method: f.Request.Method, URL: f.Request.URL, Header: f.Request.Header})
	if len(matched) == 0 {
		return nil
	}
	r := &ruled{matched: matched}
	c.ruled.Store(f.Id, r)
	for _, rule := range matched {
		if rule.Match.Status != "" {
			continue // its turn comes with the response
		}
		if rule.Actions.DelayMS > 0 {
			r.delay(f.Request.Raw().Context(), rule)
		}
		if rule.Answers() {
			return rule
		}
		if to := rule.Remote(f.Request.URL); to != nil && r.askedURL == "" {
			if (rule.By == rules.Agent || c.isAgents(f)) && c.rules.Reserved(to) {
				r.use(rule, "not applied: an agent cannot send requests to trafficmcp itself")
				continue
			}
			r.askedURL = f.Request.URL.String()
			r.redirected = true
			f.Request.URL = to // go-mitmproxy sees the change, and connects there
			if rule.By == rules.Agent {
				sendGuarded(f, forAgent)
			}
			r.use(rule, "")
		}
		if len(rule.Actions.SetRequestHeaders)+len(rule.Actions.RemoveRequestHeaders) > 0 {
			changeHeaders(f.Request.Header, rule.Actions.RemoveRequestHeaders, rule.Actions.SetRequestHeaders)
			r.use(rule, "")
		}
	}
	return nil
}

func changeHeaders(header http.Header, remove []string, set []rules.Header) {
	for _, name := range remove {
		header.Del(name)
	}
	rules.SetHeaders(header, set)
}

// delay makes an exchange wait, but only until ctx ends: then its client is gone. The rules
// of agents share one limit, because an agent can make many.
func (r *ruled) delay(ctx context.Context, rule *rules.Active) {
	milliseconds, note := rule.Actions.DelayMS, ""
	if rule.By == rules.Agent {
		if left := rules.MaxAgentDelay - r.waited; milliseconds > left {
			milliseconds, note = left, fmt.Sprintf("waited only %dms, because rules of agents can take at most %ds together", left, rules.MaxAgentDelay/1000)
		}
		r.waited += milliseconds
	}
	select {
	case <-time.After(time.Duration(milliseconds) * time.Millisecond):
	case <-ctx.Done():
	}
	r.use(rule, note)
}

// answer answers a request in place of its server, and stores the exchange.
// go-mitmproxy sends f.Response to the client as soon as it is set, and calls no
// other hook for this flow.
func (c *capture) answer(f *proxy.Flow, r *ruled, made rules.Answer) {
	// Take the whole body. The user wants to see what the program has sent, and
	// some programs do not read an answer before they have sent everything.
	source := io.Reader(f.Request.Raw().Body)
	if c.isSlow(f) {
		source = c.slowdownOf(f).reader(f.Request.Raw().Context(), network.Up, source)
	}
	upload := &bodyRecorder{source: source, kept: c.store.Record()}
	_, err := io.Copy(io.Discard, upload)
	c.uploads.Store(f.Id, upload)

	r.answer = made.Kind
	f.Response = &proxy.Response{StatusCode: made.Status, Header: made.Header, Body: made.Body}
	c.slowBody(f, made.Body)

	s := c.newSession(f)
	if err == nil {
		err = context.Cause(f.Request.Raw().Context()) // set if the client has left meanwhile
	}
	if err != nil {
		s.Error = "client disconnected before it had the answer: " + err.Error()
	}
	c.spillResponse(&s)
	c.add(f, s)
}

// spillResponse moves a large made-up body out of the memory of the store.
func (c *capture) spillResponse(s *store.Session) {
	if len(s.ResponseBody) > store.SpillThreshold {
		kept := c.store.Record()
		kept.Write(s.ResponseBody)
		kept.Finish(s, false)
	}
}

// changeRequestBody runs when the whole body is there. That never happens for a
// body that is passed on piece by piece, see noteStreamedRequest.
func (c *capture) changeRequestBody(f *proxy.Flow) {
	r := c.ruledFlow(f)
	if r == nil || r.bodyChanged {
		return
	}
	for _, rule := range r.matched {
		if len(rule.Actions.ReplaceInRequest) == 0 {
			continue
		}
		if len(f.Request.Body) == 0 {
			r.use(rule, "the request has no body")
			continue
		}
		changed, note := rule.ReplaceInRequest(f.Request.Body, f.Request.Header, c.secrets(f, rule))
		r.use(rule, about("request", note))
		if changed != nil {
			f.Request.Body = changed
			fitHeaders(f.Request.Header, len(changed))
			if c.replayOf(f) != nil {
				now := body.Decode(changed, f.Request.Header)
				c.hideFromAgent(f, c.rules.Mask().SecretsInBody(now.Text, now.MediaType))
			}
		}
	}
}

// about completes a note about a body.
func about(part, note string) string {
	if note == "" {
		return ""
	}
	return fmt.Sprintf("the %s body was not changed: %s", part, note)
}

// fitHeaders makes the headers right for a body that is not compressed any more,
// and has another length.
func fitHeaders(header http.Header, length int) {
	header.Del("Content-Encoding")
	header.Set("Content-Length", strconv.Itoa(length))
}

// changeResponseHead runs when the head of a response is there.
func (c *capture) changeResponseHead(f *proxy.Flow) {
	r := c.ruledFlow(f)
	if r == nil {
		return
	}
	if isEventStream(f.Response.Header) {
		f.Stream = true // even if a rule changes the type that says so
	}
	status := f.Response.StatusCode
	for _, rule := range r.matched {
		if !rule.MatchesStatus(status) {
			continue
		}
		if rule.Match.Status != "" && rule.Actions.DelayMS > 0 {
			r.delay(f.Request.Raw().Context(), rule)
		}
		if len(rule.Actions.SetResponseHeaders)+len(rule.Actions.RemoveResponseHeaders) > 0 {
			changeHeaders(f.Response.Header, rule.Actions.RemoveResponseHeaders, rule.Actions.SetResponseHeaders)
			r.use(rule, "")
		}
	}
}

func isEventStream(header http.Header) bool {
	return strings.Contains(header.Get("Content-Type"), "text/event-stream") // as in go-mitmproxy
}

// changeResponseBody runs when the whole body of a response is there.
func (c *capture) changeResponseBody(f *proxy.Flow) {
	r := c.ruledFlow(f)
	if r == nil {
		return
	}
	for _, rule := range r.matched {
		if len(rule.Actions.ReplaceInResponse) == 0 || !rule.MatchesStatus(f.Response.StatusCode) {
			continue
		}
		if len(f.Response.Body) == 0 {
			r.use(rule, fmt.Sprintf("the response (%d) has no body", f.Response.StatusCode))
			continue
		}
		if f.Response.StatusCode == http.StatusPartialContent {
			r.use(rule, about("response", "it is only a part of the whole one"))
			continue
		}
		changed, note := rule.ReplaceInResponse(f.Response.Body, f.Response.Header, c.secrets(f, rule))
		r.use(rule, about("response", note))
		if changed != nil {
			f.Response.Body = changed
			fitHeaders(f.Response.Header, len(changed))
		}
	}
}

const streamedNote = "it was passed on piece by piece, as all event streams and bodies over 1 MB"

func (c *capture) noteStreamedRequest(f *proxy.Flow) {
	if r := c.ruledFlow(f); r != nil {
		for _, rule := range r.matched {
			if len(rule.Actions.ReplaceInRequest) > 0 {
				r.use(rule, about("request", streamedNote))
			}
		}
	}
}

func (c *capture) noteStreamedResponse(f *proxy.Flow) {
	if r := c.ruledFlow(f); r != nil {
		for _, rule := range r.matched {
			if len(rule.Actions.ReplaceInResponse) > 0 && rule.MatchesStatus(f.Response.StatusCode) {
				r.use(rule, about("response", streamedNote))
			}
		}
	}
}

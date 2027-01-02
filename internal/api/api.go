// Package api serves the captured sessions over plain HTTP, to programs on
// this machine only (open its port with package loopback).
//
// GET /api/changes?since=N returns text: one summary line (see package summary)
// for each session with an ID above N, oldest first. The last line is always
// "next M", where M is the value to pass as since in the next call:
//
//	12 200 GET api.example.com/v1/users 1.2KB 84ms json
//	next 12
//
// GET /api/requests/{id} returns one session as JSON. Of each body, it returns
// at most the first 4 KB. Nothing is masked: headers include cookies and tokens.
//
// /mcp is the server for coding agents (see package mcp), where secrets are
// masked.
//
// Everything else belongs to the web UI. Its files are in package web, and it
// uses these endpoints:
//
//	GET /api/sessions?filter=F&before=N&limit=N    rows for the table
//	GET /api/sessions/{id}                         one session, bodies as text
//	GET /api/sessions/{id}/body/{part}?raw=1       a body as it was captured;
//	                                               part is request or response
//	GET /api/sessions/{id}/curl                    a curl command that repeats it
//	GET /api/sessions/{id}/code/{language}         the same in python, javascript or go
//	GET /api/sessions/{id}/messages?after=N        the messages of a WebSocket
//	                                               connection after number N
//	GET /api/compare?a=ID&b=ID                     what two sessions have in common
//	                                               and what not
//	GET /api/stream?filter=F&since=N               new rows, as they arrive
//	GET /api/calls?ids=N,N                         tokens and cost of calls to
//	                                               language models
//	GET /api/har?filter=F&unmask=1                 export as HAR (masked by default)
//	POST /api/har                                  import the HAR in the body
//	GET, POST /api/saz                             the same for Fiddler's format; the
//	                                               header X-Archive-Password has the
//	                                               password of an import, in base64
//
// The rules that change traffic (see package rules) are here:
//
//	GET /api/rules                    all rules in words, from top to bottom
//	GET /api/rules/{id}               one rule as JSON
//	POST /api/rules?at=N              add a rule on top, or bring one back to index N
//	PUT /api/rules/{id}               replace a rule
//	DELETE /api/rules/{id}            delete a rule, and return it
//	POST /api/rules/{id}/move         {"to": 0} is the top
//	POST /api/rules/{id}/switch       {"on": false}
//	GET /api/rules/export             all rules as a file for -rules
//	POST /api/rules/import            add the rules of such a file
//	GET /api/sessions/{id}/mock       a rule that would mock this request
//
// The user can also send requests, through the proxy like those of any program:
//
//	GET /api/sessions/{id}/draft      a captured request, ready to be edited
//	POST /api/send                    send one, wait, and return the new ID
//
// And they decide about what waits at a breakpoint, see package breakpoints:
//
//	GET  /api/paused                  the exchanges that have waited and are not finished
//	GET  /api/paused/{id}             the request or response that waits, ready to be edited
//	POST /api/paused/{id}             continue, edit, answer or drop it
//	POST /api/paused/continue         let everything go on unchanged
//
// The simulated slow network, see package network:
//
//	GET /api/network                  its settings, and the presets
//	PUT /api/network                  {"preset": "3g", "hosts": ["a.test"]}, or "" for off
//
// Those that change something want the Content-Type application/json. They
// report a mistake as {"error": "...", "field": "match.path"}.
package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/Prateeks16/sentreq/internal/breakpoints"
	"github.com/Prateeks16/sentreq/internal/loopback"
	"github.com/Prateeks16/sentreq/internal/modelapi"
	"github.com/Prateeks16/sentreq/internal/network"
	"github.com/Prateeks16/sentreq/internal/openapi"
	"github.com/Prateeks16/sentreq/internal/redact"
	"github.com/Prateeks16/sentreq/internal/rules"
	"github.com/Prateeks16/sentreq/internal/store"
	"github.com/Prateeks16/sentreq/internal/summary"
	"github.com/Prateeks16/sentreq/web"
)

// Options configures a server. Store and MCP are required.
type Options struct {
	Store *store.Store
	MCP   http.Handler     // answers the requests for /mcp
	Mask  *redact.Redactor // hides secrets in HAR and SAZ files
	Rules *rules.Set

	// Send sends a request through the proxy, and returns the ID of the new
	// session. See engine.Engine.Replay.
	Send func(context.Context, *http.Request, store.Replay) (uint64, error)

	// Breakpoints has the exchanges that wait until the user lets them go on.
	Breakpoints *breakpoints.List

	// AgentsMayWrite says that agents have tools to change traffic. The page
	// tells the user, and nothing here can change it.
	AgentsMayWrite bool

	Models *modelapi.Reader // decodes calls to language models

	Network *network.Network // the simulated one

	// Description is the OpenAPI file to compare requests with, or nil.
	Description *openapi.Description
}

// NewServer returns the server for the API and the web UI.
func NewServer(opts Options) *http.Server {
	return &http.Server{
		Handler:           newHandler(opts),
		ReadHeaderTimeout: 5 * time.Second,
	}
}

func newHandler(opts Options) http.Handler {
	if opts.Mask == nil {
		opts.Mask = redact.New(nil)
	}
	if opts.Rules == nil {
		opts.Rules = rules.NewSet(opts.Mask)
	}
	if opts.Breakpoints == nil {
		opts.Breakpoints = breakpoints.NewList()
	}
	if opts.Models == nil {
		opts.Models = modelapi.NewReader(modelapi.NewPrices())
	}
	if opts.Network == nil {
		opts.Network = network.New()
	}
	st := opts.Store
	ruleAPI := &rulesAPI{store: st, set: opts.Rules, agentsMayWrite: opts.AgentsMayWrite}
	networkAPI := &networkAPI{network: opts.Network}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/changes", func(w http.ResponseWriter, r *http.Request) {
		serveChanges(w, r, st)
	})
	mux.HandleFunc("GET /api/requests/{id}", func(w http.ResponseWriter, r *http.Request) {
		serveRequest(w, r, st)
	})
	page := newUI(st, ruleAPI, opts.Breakpoints, opts.Models, networkAPI)
	page.describe = opts.Description
	page.register(mux)
	ruleAPI.register(mux)
	(&sendAPI{store: st, set: opts.Rules, send: opts.Send}).register(mux)
	(&pausedAPI{list: opts.Breakpoints, set: opts.Rules}).register(mux)
	(&archiveAPI{store: st, mask: opts.Mask}).register(mux)
	networkAPI.register(mux)
	mux.Handle("/mcp", protectMCP(opts))
	mux.Handle("/", web.Handler())
	return protectBrowser(readRest(requireLocal(mux)))
}

// readRest reads what a handler has left of the body, before the answer goes
// out. If the client wants to end the connection after it, Go would close it with
// the body still unread. On Windows, that is an error for the client, which may
// then never see the answer.
func readRest(next http.Handler) http.Handler {
	const most, patience = 256 << 10, time.Second
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := r.Body // a handler can put a limit around it
		next.ServeHTTP(w, r)
		if r.ContentLength != 0 {
			// Go sets a new deadline for the next request.
			http.NewResponseController(w).SetReadDeadline(time.Now().Add(patience))
			io.CopyN(io.Discard, body, most)
		}
	})
}

// maxMCPUpload is enough for a tool call with the longest text that an agent can
// send, even if JSON makes it some times longer.
const maxMCPUpload = 8 << 20 // 8 MB

// protectMCP keeps the pages of other programs on this machine away from the
// tools that can change something.
func protectMCP(opts Options) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if opts.AgentsMayWrite && !fromOwnPage(r) {
			http.Error(w, "web pages cannot use the MCP server while agents may change traffic", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxMCPUpload)
		opts.MCP.ServeHTTP(w, r)
	})
}

// protectBrowser adds headers that limit what a page from this server can do.
// The UI shows text from any website. If a mistake ever let some of it become
// part of the page, the browser would still not run scripts in it, or load
// anything from other servers.
func protectBrowser(next http.Handler) http.Handler {
	const policy = "default-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", policy)
		w.Header().Set("X-Content-Type-Options", "nosniff") // believe our Content-Type
		next.ServeHTTP(w, r)
	})
}

// requireLocal keeps websites out that the user has open in a browser. The
// browser runs on this machine too, so listening on a loopback address is no
// protection against them.
//
// The Host header gives away DNS rebinding: a website can point its own name,
// say evil.example, at 127.0.0.1. For the browser, its scripts and this API are
// then the same site, but it still sends "Host: evil.example".
//
// The Origin header gives away a script that calls us by our real address. Only
// browsers send it, and it names the site that the script came from.
//
// The header loopback.AgentHeader gives away a request that an agent has sent
// through this sentreq or another one. The tools for agents have limits, and a
// request to here would have the rights of the user.
func requireLocal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopback.IsLoopback(r.Host) {
			http.Error(w, "the Host header must be localhost or a loopback address", http.StatusForbidden)
			return
		}
		if r.Header.Get(loopback.AgentHeader) != "" {
			http.Error(w, "agents can use only the MCP tools, and not send requests here", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !isLocalOrigin(origin) {
			http.Error(w, "requests from websites are not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isLocalOrigin accepts origins like "http://localhost:3000". Browsers also
// send "null", for pages that they trust even less, and that is not local.
func isLocalOrigin(origin string) bool {
	address, err := url.Parse(origin)
	return err == nil && loopback.IsLoopback(address.Host)
}

func serveChanges(w http.ResponseWriter, r *http.Request, st *store.Store) {
	since, err := parseNumber("since", r.URL.Query().Get("since"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// IDs start again at 1 when the proxy restarts. A caller that is ahead of
	// us remembers an ID from an earlier run, and everything is new to it.
	if since > st.LastID() {
		since = 0
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	next := since
	for _, s := range st.Since(since) {
		fmt.Fprintln(w, summary.Line(s))
		// Take next from the lines we send. LastID could already be higher,
		// and the caller would then miss the sessions in between.
		next = s.ID
	}
	fmt.Fprintln(w, "next", next)
}

func serveRequest(w http.ResponseWriter, r *http.Request, st *store.Store) {
	s, ok := findSession(w, r, st)
	if !ok {
		return
	}
	writeIndentedJSON(w, newSessionJSON(s))
}

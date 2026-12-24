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
//	GET /api/sessions/{id}/messages?after=N        the messages of a WebSocket
//	                                               connection after number N
//	GET /api/stream?filter=F&since=N               new rows, as they arrive
//	GET /api/har?filter=F&unmask=1                  export HAR (masked by default)
//	POST /api/har                                  import a HAR request body
package api

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
	"github.com/Prateeks16/trafficmcp/internal/summary"
	"github.com/Prateeks16/trafficmcp/web"
)

// NewServer returns the server for the API and the web UI of this store. It
// passes requests for /mcp on to mcpHandler.
func NewServer(st *store.Store, mcpHandler http.Handler, mask *redact.Redactor) *http.Server {
	return &http.Server{
		Handler:           newHandlerWithMask(st, mcpHandler, mask),
		ReadHeaderTimeout: 5 * time.Second,
	}
}

func newHandler(st *store.Store, mcpHandler http.Handler) http.Handler {
	return newHandlerWithMask(st, mcpHandler, redact.New(nil))
}

func newHandlerWithMask(st *store.Store, mcpHandler http.Handler, mask *redact.Redactor) http.Handler {
	if mask == nil {
		mask = redact.New(nil)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/changes", func(w http.ResponseWriter, r *http.Request) {
		serveChanges(w, r, st)
	})
	mux.HandleFunc("GET /api/requests/{id}", func(w http.ResponseWriter, r *http.Request) {
		serveRequest(w, r, st)
	})
	newUI(st).register(mux)
	registerHAR(mux, st, mask)
	mux.Handle("/mcp", mcpHandler)
	mux.Handle("/", web.Handler())
	return protectBrowser(requireLocal(mux))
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
func requireLocal(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !loopback.IsLoopback(r.Host) {
			http.Error(w, "the Host header must be localhost or a loopback address", http.StatusForbidden)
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

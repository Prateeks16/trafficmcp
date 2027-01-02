package api

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Prateeks16/sentreq/internal/breakpoints"
	"github.com/Prateeks16/sentreq/internal/filter"
	"github.com/Prateeks16/sentreq/internal/modelapi"
	"github.com/Prateeks16/sentreq/internal/openapi"
	"github.com/Prateeks16/sentreq/internal/store"
	"github.com/Prateeks16/sentreq/internal/summary"
)

// ui serves the endpoints that the web UI uses. Nothing in them is masked: the
// UI shows users their own traffic, on their own machine.
type ui struct {
	store *store.Store

	// run is a random name for this run of the program. IDs start again at 1
	// when the proxy restarts, and an open page could take the new sessions for
	// old ones. When the name changes, it knows that it has to start over.
	run string

	rules  *rulesAPI
	paused *breakpoints.List
	models *modelapi.Reader

	network *networkAPI

	describe *openapi.Description // or nil
}

func newUI(st *store.Store, rules *rulesAPI, paused *breakpoints.List, models *modelapi.Reader, network *networkAPI) *ui {
	return &ui{store: st, run: rand.Text(), rules: rules, paused: paused, models: models, network: network}
}

func (u *ui) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions", u.serveList)
	mux.HandleFunc("GET /api/sessions/{id}", u.serveDetail)
	mux.HandleFunc("GET /api/sessions/{id}/body/{part}", u.serveRawBody)
	mux.HandleFunc("GET /api/sessions/{id}/row", u.serveRow)
	mux.HandleFunc("GET /api/sessions/{id}/curl", u.serveCurl)
	mux.HandleFunc("GET /api/sessions/{id}/code/{language}", u.serveCode)
	mux.HandleFunc("GET /api/sessions/{id}/messages", u.serveMessages)
	mux.HandleFunc("GET /api/compare", u.serveCompare)
	mux.HandleFunc("GET /api/stream", u.serveStream)
	mux.HandleFunc("GET /api/calls", u.serveCalls)
}

const (
	defaultRows = 1000
	maxRows     = 10_000
)

// listJSON is the answer of GET /api/sessions.
type listJSON struct {
	Run    string    `json:"run"`
	LastID uint64    `json:"last_id"` // follow the stream from here to miss nothing
	Total  int       `json:"total"`   // stored sessions, whether they match or not
	Rows   []rowJSON `json:"rows"`    // the newest ones that match, oldest first
	More   bool      `json:"more"`    // there are older ones: ask with before=
}

// rowJSON is one row of the table.
type rowJSON struct {
	ID           uint64 `json:"id"`
	Status       int    `json:"status"` // 0 if the server never answered
	Method       string `json:"method"`
	Host         string `json:"host"`
	Path         string `json:"path"` // with the query; cut if it is very long
	Type         string `json:"type"`
	Open         bool   `json:"open,omitempty"` // a WebSocket connection that was open when this was sent
	RequestSize  int64  `json:"request_size"`   // of the body, or of all messages of a WebSocket
	ResponseSize int64  `json:"response_size"`
	DurationMS   int64  `json:"duration_ms"`
	StartMS      int64  `json:"start_ms"` // Unix time in milliseconds; 0 if unknown
	Failed       bool   `json:"failed"`
	Imported     bool   `json:"imported"`
	TunnelReason string `json:"tunnel_reason,omitempty"`
	Decrypted    bool   `json:"decrypted"`
	Process      string `json:"process,omitempty"` // the program that sent it, or replay, composer or phone
	Model        bool   `json:"model,omitempty"`   // it looks like a call to a language model
	Rule         string `json:"rule,omitempty"`    // what rules did: changed, mock, file, block or manual
	Replay       bool   `json:"replay,omitempty"`  // an agent sent it again
	Sent         bool   `json:"sent,omitempty"`    // the user sent it, see POST /api/send

	// These are for an exchange that has waited at a breakpoint.
	Waits      string `json:"waits,omitempty"`      // what waits now: request or response
	Unfinished bool   `json:"unfinished,omitempty"` // so there is no end, status or size yet
	Edited     string `json:"edited,omitempty"`     // what the user has changed: request, response or both
	WaitedMS   int64  `json:"waited_ms,omitempty"`  // not a part of duration_ms
}

func (u *ui) serveList(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	f, err := filter.Parse(query.Get("filter"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	before, err := parseNumber("before", query.Get("before"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	limit, err := parseNumber("limit", query.Get("limit"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if limit == 0 {
		limit = defaultRows
	}
	writeJSON(w, u.list(f, before, int(min(limit, maxRows))))
}

// serveRow returns one row as the stream sends it. The page asks for it when an
// exchange that has waited at a breakpoint has changed.
func (u *ui) serveRow(w http.ResponseWriter, r *http.Request) {
	f, err := filter.Parse(r.URL.Query().Get("filter"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s, ok := findSession(w, r, u.store); ok {
		writeJSON(w, streamRow{rowJSON: newRow(s), Match: f.Match(s)})
	}
}

// list collects at most limit rows, from the newest to the oldest. With before,
// it looks only at sessions that have a lower ID.
func (u *ui) list(f filter.Filter, before uint64, limit int) listJSON {
	// LastID comes first. A session that is added in between is then sent by
	// the stream. The other way round, nobody would send it.
	out := listJSON{Run: u.run, LastID: u.store.LastID(), Rows: []rowJSON{}}
	sessions := u.store.Since(0)
	out.Total = len(sessions)
	if len(sessions) > 0 {
		out.LastID = sessions[len(sessions)-1].ID
	}

	for _, s := range slices.Backward(sessions) {
		if (before != 0 && s.ID >= before) || !f.Match(s) {
			continue
		}
		if len(out.Rows) == limit {
			out.More = true
			break
		}
		out.Rows = append(out.Rows, newRow(s))
	}
	slices.Reverse(out.Rows)
	return out
}

func newRow(s store.Session) rowJSON {
	host, path := hostAndPath(s.URL)
	sent := s.RequestSize
	if s.WebSocket != nil {
		sent = s.WebSocket.SentBytes
	}
	var at store.Breakpoint
	if s.Breakpoint != nil {
		at = *s.Breakpoint
	}
	return rowJSON{
		ID:           s.ID,
		Status:       s.Status,
		Method:       s.Method,
		Host:         host,
		Path:         shorten(path),
		Type:         summary.SessionType(s),
		RequestSize:  sent,
		ResponseSize: summary.ReceivedBytes(s),
		Open:         s.WebSocket != nil && s.WebSocket.Open,
		DurationMS:   s.Duration.Milliseconds(),
		StartMS:      unixMilli(s.Start),
		Failed:       s.Error != "",
		Decrypted:    s.Decrypted,
		Process:      s.Sender.Process().Name,
		Imported:     s.Imported,
		Model:        modelapi.Is(s),
		TunnelReason: s.TunnelReason,
		Rule:         summary.RuleMark(s),
		Replay:       s.Replay != nil && !s.Replay.ByUser,
		Sent:         s.Replay != nil && s.Replay.ByUser,
		Waits:        at.Waits,
		Unfinished:   at.Open,
		Edited:       at.Edited,
		WaitedMS:     at.Waited.Milliseconds(),
	}
}

// unixMilli gives the page a time it can do sums with. A zero time stays 0, so
// that the page can tell "unknown" from a real moment.
func unixMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// hostAndPath splits a URL into two columns. It does not use url.Parse, because
// that rejects the plain "host:port" which the store has for failed connections.
func hostAndPath(address string) (host, path string) {
	if _, rest, found := strings.Cut(address, "://"); found {
		address = rest
	}
	host = address
	if end := strings.IndexAny(address, "/?#"); end >= 0 {
		host, path = address[:end], address[end:]
	}
	return host[strings.LastIndex(host, "@")+1:], path // drops "user:password@"
}

// shorten cuts a path to what a wide screen can show. Some URLs have thousands
// of characters, and the page holds all rows in memory.
func shorten(path string) string {
	const maxPath = 300
	if len(path) <= maxPath {
		return path
	}
	return strings.ToValidUTF8(path[:maxPath], "") + "…"
}

// parseNumber reads a number from the query. It treats a missing one as 0.
func parseNumber(name, text string) (uint64, error) {
	if text == "" {
		return 0, nil
	}
	number, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a whole number, 0 or higher", name)
	}
	return number, nil
}

// findSession returns the session that the path of a request names. If there is
// none, it answers the request with an error, and reports false.
func findSession(w http.ResponseWriter, r *http.Request, st *store.Store) (store.Session, bool) {
	id, err := strconv.ParseUint(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "the request ID must be a whole number", http.StatusBadRequest)
		return store.Session{}, false
	}
	s, ok := st.Get(id)
	if !ok {
		http.Error(w, fmt.Sprintf("no request with ID %d (it may have been dropped to save memory)", id), http.StatusNotFound)
	}
	return s, ok
}

package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/filter"
)

// pingInterval is how long the stream stays silent at most. Writing something
// is the only way to notice a client that has gone without a goodbye.
const pingInterval = 15 * time.Second

// streamRow is a row for the stream. Sessions that do not match the filter are
// sent too, because the page counts them.
type streamRow struct {
	rowJSON
	Match bool `json:"match"`
}

// serveStream sends every new session as soon as it is stored, in the format of
// Server-Sent Events. That is an answer which never ends, made of small texts
// with an empty line after each:
//
//	id: 12
//	data: {"id":12,"status":200,...,"match":true}
//
// In the browser, an EventSource reads it. After a broken connection, it comes
// back by itself, and says in the Last-Event-ID header where it stopped.
//
// The first event is called "hello" and names the run of the program, see ui.
// One called "rules" comes next, and again after every change of the rules, with
// the JSON of ruleStateJSON. "network" is the same for the simulated network, with
// networkJSON. "paused" is the list of GET /api/paused, also at the
// start and after every change. The rows it is about have been sent before, but
// what they say can have changed.
func (u *ui) serveStream(w http.ResponseWriter, r *http.Request) {
	f, err := filter.Parse(r.URL.Query().Get("filter"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// The address of an EventSource never changes, so after a reconnect it has
	// an old value for since. The header is the newer one.
	since, err := parseNumber("since", cmp.Or(r.Header.Get("Last-Event-ID"), r.URL.Query().Get("since")))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if since > u.store.LastID() {
		since = 0 // an ID from before a restart, as in serveChanges
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	fmt.Fprintf(w, "event: hello\ndata: {\"run\":%q}\n\n", u.run)

	// The context ends when the client closes the connection.
	ctx, flusher := r.Context(), http.NewResponseController(w)
	known := -1 // the version of the rules that the page knows
	knownNetwork := -1
	var told []byte // the last list of paused exchanges
	for {
		// Read this before the sessions: the page has to know a row that the list
		// names. Whatever changes after this wakes us up again.
		paused, pausedChanged := u.paused.All()
		_, _, rulesChanged := u.rules.set.Changes()
		if state := u.rules.state(); state.Version != known {
			data, _ := json.Marshal(state) // cannot fail with plain fields
			fmt.Fprintf(w, "event: rules\ndata: %s\n\n", data)
			known = state.Version
		}
		_, _, networkChanged := u.network.network.Now()
		if state := u.network.state(); state.Version != knownNetwork {
			data, _ := json.Marshal(state) // cannot fail with plain fields
			fmt.Fprintf(w, "event: network\ndata: %s\n\n", data)
			knownNetwork = state.Version
		}
		last := u.store.LastID()
		for _, s := range u.store.Since(since) {
			data, err := json.Marshal(streamRow{rowJSON: newRow(s), Match: f.Match(s)})
			if err != nil {
				return // cannot happen with plain fields
			}
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", s.ID, data)
			since = s.ID
		}
		// An exchange too big to retain can still advance the store cursor.
		since = max(since, last)
		if data, _ := json.Marshal(pausedRows(paused)); !bytes.Equal(data, told) {
			fmt.Fprintf(w, "event: paused\ndata: %s\n\n", data)
			told = data
		}
		// Without Flush, the server would collect a few kilobytes first.
		if err := flusher.Flush(); err != nil {
			return
		}
		if !u.waitForNew(ctx, since, rulesChanged, pausedChanged, networkChanged) {
			if ctx.Err() != nil {
				return
			}
			fmt.Fprint(w, ": ping\n\n") // a comment, which the browser ignores
		}
	}
}

// waitForNew reports whether there is a session after since. It returns false
// when the client has gone, when the rules, the paused exchanges or the network have
// changed, or when it is time for a ping.
func (u *ui) waitForNew(ctx context.Context, since uint64, rulesChanged, pausedChanged, networkChanged <-chan struct{}) bool {
	ctx, cancel := context.WithTimeout(ctx, pingInterval)
	defer cancel()
	go func() {
		select {
		case <-rulesChanged:
			cancel()
		case <-pausedChanged:
			cancel()
		case <-networkChanged:
			cancel()
		case <-ctx.Done():
		}
	}()
	return u.store.Wait(ctx, since) == nil
}

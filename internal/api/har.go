package api

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

const maxHARUpload = 512 << 20

func registerHAR(mux *http.ServeMux, st *store.Store, mask *redact.Redactor) {
	mux.HandleFunc("GET /api/har", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		f, err := filter.Parse(query.Get("filter"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		exportMask := mask
		if query.Get("unmask") == "1" {
			exportMask = nil
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Disposition", `attachment; filename="trafficmcp.har"`)
		w.Header().Set("Cache-Control", "no-store")
		if _, err := har.ExportFiltered(st.Since(0), w, f, exportMask); err != nil {
			// End the stream as failed, so clients never save a partial file
			// thinking the export succeeded.
			panic(http.ErrAbortHandler)
		}
	})
	mux.HandleFunc("POST /api/har", func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > maxHARUpload {
			http.Error(w, "HAR exceeds the 512 MB upload limit", http.StatusRequestEntityTooLarge)
			return
		}
		input := http.MaxBytesReader(w, r.Body, maxHARUpload)
		defer input.Close()
		result, err := har.ReadEntries(input, func(s store.Session) { st.AddImported(s) })
		if err != nil {
			status := http.StatusBadRequest
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			http.Error(w, fmt.Sprintf("HAR import stopped. %s %v", result, err), status)
			return
		}
		writeJSON(w, result)
	})
}

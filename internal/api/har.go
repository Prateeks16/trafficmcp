package api

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/Prateeks16/trafficmcp/internal/archive"
	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/saz"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// maxArchiveUpload is for a HAR or SAZ file.
const maxArchiveUpload = 512 << 20

// archiveAPI exports and imports the exchanges as files.
type archiveAPI struct {
	store *store.Store
	mask  *redact.Redactor
}

func (a *archiveAPI) register(mux *http.ServeMux) {
	readers := map[string]func(r *http.Request, in io.Reader, password string) (har.ImportResult, error){
		archive.HAR.Name: func(_ *http.Request, in io.Reader, _ string) (har.ImportResult, error) {
			return har.ReadEntries(in, a.add)
		},
		archive.SAZ.Name: a.readSAZ,
	}
	for _, format := range []archive.Format{archive.HAR, archive.SAZ} {
		mux.HandleFunc("GET "+format.Path(), func(w http.ResponseWriter, r *http.Request) { a.export(w, r, format) })
		mux.HandleFunc("POST "+format.Path(), func(w http.ResponseWriter, r *http.Request) {
			a.importFile(w, r, format, readers[format.Name])
		})
	}
}

func (a *archiveAPI) add(s store.Session) { a.store.AddImported(s) }

func (a *archiveAPI) export(w http.ResponseWriter, r *http.Request, format archive.Format) {
	query := r.URL.Query()
	f, err := filter.Parse(query.Get("filter"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	mask := a.mask
	if query.Get("unmask") == "1" {
		mask = nil
	}
	w.Header().Set("Content-Type", format.MediaType)
	w.Header().Set("Content-Disposition", `attachment; filename="trafficmcp`+format.Extension+`"`)
	w.Header().Set("Cache-Control", "no-store")
	if _, err := format.Export(a.store.Since(0), w, f, mask); err != nil {
		// End the stream as failed, so clients never save a partial file
		// thinking the export succeeded.
		panic(http.ErrAbortHandler)
	}
}

func (a *archiveAPI) importFile(w http.ResponseWriter, r *http.Request, format archive.Format, read func(*http.Request, io.Reader, string) (har.ImportResult, error)) {
	if !fromOwnPage(r) {
		http.Error(w, "only the web UI of trafficmcp can do this in a browser", http.StatusForbidden)
		return
	}
	if r.ContentLength > maxArchiveUpload {
		http.Error(w, format.Name+" exceeds the 512 MB upload limit", http.StatusRequestEntityTooLarge)
		return
	}
	password, err := base64.StdEncoding.DecodeString(r.Header.Get(archive.PasswordHeader))
	if err != nil {
		http.Error(w, archive.PasswordHeader+" is not in base64", http.StatusBadRequest)
		return
	}
	input := http.MaxBytesReader(w, r.Body, maxArchiveUpload)
	defer input.Close()
	result, err := read(r, input, string(password))
	if err != nil {
		status := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		http.Error(w, fmt.Sprintf("%s import stopped. %s %v", format.Name, result, err), status)
		return
	}
	writeJSON(w, result)
}

// readSAZ needs the whole file first, because the list of what is in a zip archive
// comes at its end.
func (a *archiveAPI) readSAZ(r *http.Request, in io.Reader, password string) (har.ImportResult, error) {
	file, err := a.store.TempFile()
	if err != nil {
		return har.ImportResult{}, err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	size, err := io.Copy(file, in)
	if err != nil {
		return har.ImportResult{}, err
	}
	return saz.ReadProtected(r.Context(), file, size, password, a.add)
}

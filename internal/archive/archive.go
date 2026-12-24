// Package archive knows the kinds of files that the captured exchanges can be saved
// in. Both have the same content, and both mask secrets by the same rules.
package archive

import (
	"io"
	"path/filepath"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/har"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/saz"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// PasswordHeader has the password of an archive to import, in base64. It is not in the
// address, because addresses end up in logs.
const PasswordHeader = "X-Archive-Password"

// Format is one of these kinds.
type Format struct {
	Name      string // for people
	Extension string // of its files; also the end of its address in the API
	MediaType string

	// Export writes the sessions that match, and returns how many there were. A
	// nil redactor asks for the raw values.
	Export func([]store.Session, io.Writer, filter.Filter, *redact.Redactor) (int, error)
}

var (
	HAR = Format{Name: "HAR", Extension: ".har", MediaType: "application/json", Export: har.ExportFiltered}
	SAZ = Format{Name: "SAZ", Extension: ".saz", MediaType: "application/vnd.telerik-fiddler.sessionarchive", Export: saz.ExportFiltered}
)

// ForFile returns the format that the name of a file asks for, or else usual.
func ForFile(name string, usual Format) Format {
	for _, f := range []Format{HAR, SAZ} {
		if strings.EqualFold(filepath.Ext(name), f.Extension) {
			return f
		}
	}
	return usual
}

// Path is the address of this format in the API.
func (f Format) Path() string { return "/api/" + strings.TrimPrefix(f.Extension, ".") }

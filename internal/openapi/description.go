package openapi

import (
	"path/filepath"

	"github.com/Prateeks16/sentreq/internal/body"
	"github.com/Prateeks16/sentreq/internal/store"
	"github.com/Prateeks16/sentreq/internal/summary"
)

// A Description is the file that the user has chosen for all requests.
type Description struct {
	Files *Files
	Path  string
	Hosts Hosts
}

// Name is how the description is called in messages.
func (d *Description) Name() string { return filepath.Base(d.Path) }

// Check compares an exchange with the file as it is now. The result is nil if
// the description is not about this address.
func (d *Description) Check(x Exchange) (*Result, error) {
	spec, err := d.Files.Open(d.Path)
	if err != nil {
		return nil, err
	}
	return spec.Check(x, d.Hosts), nil
}

// ExchangeOf prepares a captured exchange. The caller reads the bodies, as not
// everybody may see all of them.
func ExchangeOf(s store.Session, read func(request bool) (decoded body.Body, whole bool)) Exchange {
	x := Exchange{
		Method: s.Method, URL: s.URL, Status: s.Status,
		RequestHeader: s.RequestHeader, ResponseHeader: s.ResponseHeader,
		RequestBody: bodyOf(s.RequestSize, true, read),
	}
	mark := summary.RuleMark(s)
	if s.WebSocket != nil || (mark != "" && mark != summary.RuleChanged) {
		x.Status = 0 // the server did not say this
	}
	if x.Status != 0 {
		x.ResponseBody = bodyOf(s.ResponseSize, false, read)
	}
	return x
}

func bodyOf(size int64, request bool, read func(bool) (body.Body, bool)) Body {
	if size == 0 {
		return Body{}
	}
	decoded, whole := read(request)
	out := Body{Size: size, Text: decoded.Text}
	switch {
	case !whole:
		out.Missing = "not all of it was captured"
	case !decoded.IsText:
		out.Missing = "it is not text"
	}
	return out
}

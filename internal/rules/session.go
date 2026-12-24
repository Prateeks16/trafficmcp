package rules

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"unicode/utf8"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// MockOf returns a rule that answers requests like the captured one with the
// captured response.
func MockOf(s store.Session) (Rule, error) {
	r, err := MockHeadOf(s)
	if err != nil {
		return Rule{}, err
	}
	raw, err := s.ReadBody(false, -1)
	if err != nil {
		return Rule{}, errors.New("the captured body is no longer there")
	}
	if !s.ResponseDecoded && int64(len(raw)) < s.ResponseSize {
		return Rule{}, errors.New("only a part of the response body was captured, so it cannot be used for a mock")
	}
	data, _, err := body.DecodeAll(raw, s.BodyHeaders(false))
	if err != nil {
		return Rule{}, fmt.Errorf("the captured body cannot be used for a mock: %w", err)
	}
	if len(data) > MaxBody {
		return Rule{}, fmt.Errorf("the response body is larger than %d MB, which is too large for a mock; answer with a file instead", MaxBody>>20)
	}
	if utf8.Valid(data) {
		r.Actions.Mock.Body = string(data)
	} else {
		r.Actions.Mock.BodyBase64 = data
	}
	return r, nil
}

// MockHeadOf is MockOf without the body.
func MockHeadOf(s store.Session) (Rule, error) {
	r, err := matchOf(s)
	if err != nil {
		return Rule{}, err
	}
	mock := &Mock{Status: http.StatusOK, Headers: keptHeaders(s.ResponseHeader)}
	if s.Status >= 200 { // else the server never answered
		mock.Status = s.Status
	}
	r.Actions.Mock = mock
	r.Name = r.usualName()
	return r, nil
}

// matchOf returns a rule without actions, for requests like the captured one.
func matchOf(s store.Session) (Rule, error) {
	switch {
	case s.TunnelReason != "" || s.Method == http.MethodConnect:
		return Rule{}, errors.New("the real request is not known, because the connection was not decrypted")
	case s.WebSocket != nil:
		return Rule{}, errors.New("rules do not apply to WebSocket connections")
	}
	// A rule is compared with what the client asks for, and not with the address
	// that another rule made of it.
	address, err := url.Parse(cmp.Or(s.AskedURL, s.URL))
	if err != nil || address.Host == "" {
		return Rule{}, errors.New("the address of this request is not valid")
	}
	path := cmp.Or(address.EscapedPath(), "/")
	return Rule{Match: Match{Host: address.Host, Path: path, Method: s.Method}}, nil
}

// keptHeaders leaves out the headers about the transfer, and the date.
func keptHeaders(header http.Header) []Header {
	var kept []Header
	for name, values := range header {
		if name == "Content-Encoding" || name == "Date" || CheckHeader(Header{Name: name}) != nil {
			continue
		}
		for _, value := range values {
			if h := (Header{Name: name, Value: value}); CheckHeader(h) == nil {
				kept = append(kept, h)
			}
		}
	}
	slices.SortStableFunc(kept, func(a, b Header) int { return cmp.Compare(a.Name, b.Name) })
	return kept
}

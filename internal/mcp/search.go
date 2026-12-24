package mcp

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/body"
	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/secrets"
	"github.com/Prateeks16/trafficmcp/internal/store"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

const (
	defaultSearchLimit = 20

	// snippetContext is how many bytes a snippet shows on each side.
	snippetContext = 60
)

type searchArgs struct {
	Text   string `json:"text" jsonschema:"the text to find; not a pattern"`
	Filter string `json:"filter,omitempty" jsonschema:"search only in requests that match, for example: type:json"`
	Limit  int    `json:"limit,omitempty" jsonschema:"number of requests to return, 20 by default"`
}

func (t *tools) search(ctx context.Context, args searchArgs) (string, error) {
	if strings.TrimSpace(args.Text) == "" {
		return "", errors.New("text is empty; to list requests without searching, use list_requests")
	}
	f, err := filter.Parse(args.Filter)
	if err != nil {
		return "", err
	}
	limit := args.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	// QuoteMeta turns the text into a pattern that matches just that text.
	pattern := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(args.Text))

	var found []string
	sessions := t.source.Since(0)
	for i := len(sessions) - 1; i >= 0 && len(found) < limit; i-- { // newest first
		// Searching through many large bodies takes a while, so stop when the
		// agent is no longer interested.
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		s, ok := t.match(f, sessions[i])
		if !ok {
			continue
		}
		if hit, ok := t.searchSession(s, pattern); ok {
			found = append(found, summary.Line(s)+"\n  "+hit)
		}
	}

	if len(found) == 0 {
		return t.nothingFound(len(sessions)), nil
	}
	note := fmt.Sprintf("%d found, newest first:\n", len(found))
	if len(found) == limit {
		note = fmt.Sprintf("The newest %d that match. There may be more: use a filter, or a higher limit.\n", limit)
	}
	return note + captured(strings.Join(found, "\n")), nil
}

// searchSession returns where the pattern occurs first, with the text around it.
// It searches the masked text only, so that nobody can test guesses of a secret.
func (t *tools) searchSession(s store.Session, pattern *regexp.Regexp) (string, bool) {
	if hit, ok := snippet("URL", s.URL, pattern); ok {
		return hit, true
	}
	for _, line := range headerLines(s.RequestHeader, t.mask(s)) {
		if hit, ok := snippet("request header", line, pattern); ok {
			return hit, true
		}
	}
	for _, line := range headerLines(s.ResponseHeader, t.mask(s)) {
		if hit, ok := snippet("response header", line, pattern); ok {
			return hit, true
		}
	}
	if hit, ok := t.searchBody(s, partRequest, pattern); ok {
		return hit, true
	}
	if hit, ok := t.searchBody(s, partResponse, pattern); ok {
		return hit, true
	}
	return t.searchMessages(s, pattern)
}

func (t *tools) searchBody(s store.Session, part string, pattern *regexp.Regexp) (string, bool) {
	// Masking is much slower than searching. So first look whether the text
	// occurs in the body at all, which it mostly does not.
	request := part == partRequest
	raw, err := s.ReadBody(request, -1)
	decoded := body.Decode(raw, s.BodyHeaders(request))
	if err != nil || !pattern.MatchString(decoded.Text) {
		return "", false
	}
	return snippet(part+" body", secrets.ForBody(s, request, len(raw), t.mask(s)).Body(decoded.Text, decoded.MediaType), pattern)
}

func snippet(place, text string, pattern *regexp.Regexp) (string, bool) {
	match := pattern.FindStringIndex(text)
	if match == nil {
		return "", false
	}
	start := runeStart(text, max(match[0]-snippetContext, 0))
	end := runeStart(text, min(match[1]+snippetContext, len(text)))

	// Fields and Join turn line breaks and indentation into single spaces.
	line := strings.Join(strings.Fields(text[start:end]), " ")
	if start > 0 {
		line = "..." + line
	}
	if end < len(text) {
		line += "..."
	}
	return place + ": " + line, true
}

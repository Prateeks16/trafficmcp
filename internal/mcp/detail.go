package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

// The values of the part argument.
const (
	partRequest  = "request"
	partResponse = "response"
)

const (
	defaultBodyLimit = 4096
	maxBodyLimit     = 65536
)

type idArgs struct {
	ID uint64 `json:"id" jsonschema:"the number at the start of a line in a list"`
}

func (t *tools) getRequest(_ context.Context, args idArgs) (string, error) {
	s, err := t.find(args.ID)
	if err != nil {
		return "", err
	}
	return t.detail(s), nil
}

func (t *tools) find(id uint64) (store.Session, error) {
	s, ok := t.source.Get(id)
	if !ok {
		return store.Session{}, fmt.Errorf("there is no request %d (it never existed, or was dropped to save memory)", id)
	}
	return t.safe(s), nil
}

// detail describes one session. Our own words stand outside of the markers, and
// everything that was captured inside.
func (t *tools) detail(s store.Session) string {
	var out strings.Builder
	if s.Imported {
		out.WriteString("Imported from HAR.\n")
	}
	if s.TunnelReason != "" {
		fmt.Fprintf(&out, "Tunnel %d (%s), took %s, up %s, down %s.\n", s.ID, s.TunnelReason, s.Duration.Round(time.Millisecond), summary.Size(s.RequestSize), summary.Size(s.ResponseSize))
		out.WriteString(captured(s.URL + "\n" + s.Error))
		return out.String()
	}
	fmt.Fprintf(&out, "Request %d: %s\n", s.ID, outcome(s))
	if s.WebSocket != nil {
		fmt.Fprintln(&out, describeWebSocket(s.WebSocket))
	}
	fmt.Fprintf(&out, "Started %s, took %s. %s.\n", s.Start.Format(time.RFC3339), s.Duration.Round(time.Millisecond), connection(s))

	head := []string{s.Method + " " + s.URL + " " + s.Proto}
	if s.Error != "" {
		head = append(head, "Error: "+s.Error)
	}
	if s.WebSocket != nil && s.WebSocket.CloseReason != "" {
		head = append(head, "Closed because: "+t.redactor.Text(s.WebSocket.CloseReason))
	}
	head = append(head, "", "Request headers:")
	head = append(head, t.headerLines(s.RequestHeader)...)
	if s.Status != 0 {
		head = append(head, "", "Response headers:")
		head = append(head, t.headerLines(s.ResponseHeader)...)
	}
	out.WriteString(captured(strings.Join(head, "\n")))
	if s.WebSocket != nil { // it has messages instead of bodies
		t.writeMessages(&out, s)
		return out.String()
	}

	t.writeBody(&out, s, partRequest)
	if s.Status != 0 {
		t.writeBody(&out, s, partResponse)
	}
	return out.String()
}

func outcome(s store.Session) string {
	if s.Status == 0 {
		return "failed, the server never answered"
	}
	text := strings.TrimSpace(fmt.Sprintf("status %d %s", s.Status, http.StatusText(s.Status)))
	if s.Error != "" {
		text += ", but then failed"
	}
	return text
}

func connection(s store.Session) string {
	switch {
	case s.Decrypted:
		return "HTTPS, decrypted by the proxy"
	case s.Method == http.MethodConnect:
		return "HTTPS, but there was no connection to the server, so the real request is unknown"
	default:
		return "Plain HTTP, not encrypted"
	}
}

// writeBody writes the start of a body, or an outline if it is large JSON.
func (t *tools) writeBody(out *strings.Builder, s store.Session, part string) {
	view := t.readBody(s, part)
	label := strings.ToUpper(part[:1]) + part[1:] + " body"
	if view.Size == 0 {
		fmt.Fprintf(out, "%s: empty%s\n", label, view.missing)
		return
	}
	fmt.Fprintf(out, "%s: %s", label, view.describe())
	if !view.IsText {
		out.WriteString("\n")
		return
	}

	if len(view.Text) <= defaultBodyLimit {
		fmt.Fprintf(out, "\n%s", captured(view.Text))
		return
	}
	if shape, ok := summary.Shape(view.Text); ok {
		fmt.Fprintf(out, ". This is its outline. Read it with get_body(id=%d, part=%q).\n%s", s.ID, part, captured(shape))
		return
	}
	text, end := slice(view.Text, 0, defaultBodyLimit)
	fmt.Fprintf(out, ". This is the start. Read on with get_body(id=%d, part=%q, offset=%d).\n%s", s.ID, part, end, captured(text))
}

type bodyArgs struct {
	ID     uint64 `json:"id" jsonschema:"the number at the start of a line in a list"`
	Part   string `json:"part,omitempty" jsonschema:"\"response\" (the default), \"request\", or \"messages\" for those of a WebSocket"`
	Offset int    `json:"offset,omitempty" jsonschema:"where to start, in bytes; 0 by default"`
	Limit  int    `json:"limit,omitempty" jsonschema:"how many bytes to return; 4096 by default, at most 65536"`
	Shape  bool   `json:"shape,omitempty" jsonschema:"true returns an outline of a JSON body instead of its text"`
}

func (t *tools) getBody(_ context.Context, args bodyArgs) (string, error) {
	part := args.Part
	if part == "" {
		part = partResponse
	}
	if part != partRequest && part != partResponse && part != partMessages {
		return "", fmt.Errorf("part must be %q, %q or %q, not %q", partResponse, partRequest, partMessages, part)
	}
	if args.Offset < 0 {
		return "", errors.New("offset must be 0 or higher")
	}
	s, err := t.find(args.ID)
	if err != nil {
		return "", err
	}

	title := fmt.Sprintf("The %s body of request %d", part, s.ID)
	var view bodyView
	if part == partMessages {
		if s.WebSocket == nil {
			return "", fmt.Errorf("request %d is not a WebSocket connection, so it has no messages", s.ID)
		}
		title = fmt.Sprintf("The list of messages of request %d", s.ID)
		view = t.readMessages(s)
	} else {
		view = t.readBody(s, part)
	}
	switch {
	case view.Size == 0:
		return title + " is empty" + view.missing + ".\n", nil
	case !view.IsText:
		return title + " is " + view.describe() + ". It cannot be shown as text.\n", nil
	case args.Shape:
		shape, ok := summary.Shape(view.Text)
		if !ok {
			return "", errors.New("the body is not valid JSON, so it has no outline; leave out shape to read it")
		}
		return title + " (" + view.describe() + ") has this outline:\n" + captured(shape), nil
	}

	text, end := slice(view.Text, args.Offset, bodyLimit(args.Limit))
	next := "end"
	if end < len(view.Text) {
		next = fmt.Sprint(end)
	}
	return fmt.Sprintf("%s: bytes %d to %d of %d%s. Next offset: %s.\n%s",
		title, end-len(text), end, len(view.Text), view.missing, next, captured(text)), nil
}

func bodyLimit(limit int) int {
	if limit <= 0 {
		return defaultBodyLimit
	}
	return min(limit, maxBodyLimit)
}

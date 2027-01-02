package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Prateeks16/sentreq/internal/store"
	"github.com/Prateeks16/sentreq/internal/summary"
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

type requestArgs struct {
	ID          uint64 `json:"id" jsonschema:"the number at the start of a line in a list"`
	CompareWith uint64 `json:"compare_with,omitempty" jsonschema:"the ID of another request: returns only what differs between the two"`
}

type idArgs struct {
	ID uint64 `json:"id" jsonschema:"the number at the start of a line in a list"`
}

func (t *tools) getRequest(_ context.Context, args requestArgs) (string, error) {
	if args.CompareWith != 0 {
		return t.compare(args.ID, args.CompareWith)
	}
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
		out.WriteString("Imported from a HAR or SAZ file.\n")
	}
	if s.TunnelReason != "" {
		fmt.Fprintf(&out, "Tunnel %d (%s), took %s, up %s, down %s.\n", s.ID, s.TunnelReason, s.Duration.Round(time.Millisecond), summary.Size(s.RequestSize), summary.Size(s.ResponseSize))
		out.WriteString(describeSlowdown(s))
		out.WriteString(captured(s.URL + "\n" + s.Error))
		return out.String()
	}
	fmt.Fprintf(&out, "Request %d: %s\n", s.ID, outcome(s))
	out.WriteString(describeRules(s))
	out.WriteString(describeSlowdown(s))
	if s.WebSocket != nil {
		fmt.Fprintln(&out, describeWebSocket(s.WebSocket))
	}
	fmt.Fprintf(&out, "Started %s, took %s. %s.\n", s.Start.Format(time.RFC3339), s.Duration.Round(time.Millisecond), connection(s))

	head := []string{s.Method + " " + s.URL + " " + s.Proto}
	if process := s.Sender.Process(); process.PID != 0 {
		head = append(head, fmt.Sprintf("Sent by: %s (PID %d)", process.Name, process.PID))
	} else if process.Name != "" {
		head = append(head, "Sent by: "+process.Name)
	}
	if s.AskedURL != "" {
		head = append(head, "The client asked for: "+s.AskedURL)
	}
	if s.Error != "" {
		head = append(head, "Error: "+s.Error)
	}
	if s.Slowed != nil {
		head = append(head, "Simulated network: "+t.mask(s).Text(s.Slowed.Network))
	}
	if s.Comment != "" {
		start, _ := slice(t.mask(s).Text(s.Comment), 0, 1000)
		head = append(head, "Comment in the imported file: "+start)
	}
	for _, use := range s.Rules { // a name can come from a captured URL
		head = append(head, strings.TrimSuffix("Rule: "+t.mask(s).Text(use.Name)+" - "+t.mask(s).Text(use.Note), " - "))
	}
	if s.WebSocket != nil && s.WebSocket.CloseReason != "" {
		head = append(head, "Closed because: "+t.mask(s).Text(s.WebSocket.CloseReason))
	}
	head = append(head, t.describeProblems(s)...)
	head = append(head, "", "Request headers:")
	head = append(head, headerLines(s.RequestHeader, t.mask(s))...)
	if s.Status != 0 {
		head = append(head, "", "Response headers:")
		head = append(head, headerLines(s.ResponseHeader, t.mask(s))...)
	}
	out.WriteString(captured(strings.Join(head, "\n")))
	if s.WebSocket != nil { // it has messages instead of bodies
		t.writeMessages(&out, s)
		return out.String()
	}

	if call, ok := t.models.Read(s); ok {
		t.writeModelCall(&out, s, call)
		return out.String()
	}
	t.writeBody(&out, s, partRequest)
	if s.Status != 0 {
		t.writeBody(&out, s, partResponse)
	}
	return out.String()
}

// describeRules warns that this is not what the program and the server would
// have said to each other without sentreq.
func describeRules(s store.Session) string {
	var text string
	switch summary.RuleMark(s) {
	case "":
	case "manual":
		text = "The response is not real: the user has written it by hand at a breakpoint of sentreq. The server never saw this request.\n"
	case summary.RuleChanged:
		text = "Rules of sentreq took part in this exchange. The request is as the server got it, and the response as the client got it.\n"
	default:
		text = "The response is not real: a rule of sentreq gave it (" + s.Answer + "). The server never saw this request.\n"
	}
	text += describeBreakpoint(s.Breakpoint)
	if s.Replay != nil && s.Replay.ByUser {
		text += "The user sent this request from the web UI of sentreq, and no program did.\n"
		if s.Replay.Of != 0 {
			text += fmt.Sprintf("It is based on request %d.\n", s.Replay.Of)
		}
	} else if s.Replay != nil && s.Replay.Of != 0 {
		text += fmt.Sprintf("This is a replay of request %d, and not from the program itself.\n", s.Replay.Of)
	} else if s.Replay != nil {
		text += "This is a replay, and not from the program itself.\n"
	}
	return text
}

// describeSlowdown keeps an agent from looking for the reason at the server. It does
// not say the name of the network, which an imported file could have made up.
func describeSlowdown(s store.Session) string {
	switch {
	case s.Slowed == nil:
		return ""
	case s.Status == 0 && s.Error != "":
		return "The user simulates a bad network with sentreq, and this request went over it. So the reason of the failure may not be the server.\n"
	}
	return fmt.Sprintf("The user simulates a slow network with sentreq. It added about %s to the time of this request, so do not blame the server for that.\n", s.Slowed.Added.Round(time.Millisecond))
}

func describeBreakpoint(at *store.Breakpoint) string {
	if at == nil {
		return ""
	}
	var text string
	switch at.Edited {
	case "":
	case "both":
		text = "The user has edited the request and the response at a breakpoint of sentreq.\n"
	default:
		text = "The user has edited the " + at.Edited + " at a breakpoint of sentreq.\n"
	}
	switch {
	case at.Waits != "":
		text += "The " + at.Waits + " waits at a breakpoint until the user lets it go on in the web UI of sentreq. You cannot do that; ask the user, and get this request again later.\n"
	case at.Open:
		text += "This exchange is not finished yet. Get it again later.\n"
	default:
		text += fmt.Sprintf("It waited at a breakpoint for %s, which the time below does not include.\n", at.Waited.Round(time.Millisecond))
	}
	return text
}

func outcome(s store.Session) string {
	if s.Status == 0 && s.Breakpoint != nil && s.Breakpoint.Open {
		return "no answer yet"
	}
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
	Part   string `json:"part,omitempty" jsonschema:"\"response\" (the default), \"request\", or \"messages\" for those of a WebSocket, or \"conversation\" for a call to a language model"`
	Offset int    `json:"offset,omitempty" jsonschema:"where to start, in bytes; 0 by default"`
	Limit  int    `json:"limit,omitempty" jsonschema:"how many bytes to return; 4096 by default, at most 65536"`
	Shape  bool   `json:"shape,omitempty" jsonschema:"true returns an outline of a JSON body instead of its text"`
}

func (t *tools) getBody(_ context.Context, args bodyArgs) (string, error) {
	part := args.Part
	if part == "" {
		part = partResponse
	}
	if part != partRequest && part != partResponse && part != partMessages && part != partConversation {
		return "", fmt.Errorf("part must be %q, %q, %q or %q, not %q", partResponse, partRequest, partMessages, partConversation, part)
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
	switch part {
	case partMessages:
		if s.WebSocket == nil {
			return "", fmt.Errorf("request %d is not a WebSocket connection, so it has no messages", s.ID)
		}
		title = fmt.Sprintf("The list of messages of request %d", s.ID)
		view = t.readMessages(s)
	case partConversation:
		call, ok := t.models.Read(s)
		if !ok {
			return "", fmt.Errorf("request %d is not a call to a language model, so it has no conversation", s.ID)
		}
		title = fmt.Sprintf("The conversation of request %d", s.ID)
		view = t.readConversation(s, call)
	default:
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

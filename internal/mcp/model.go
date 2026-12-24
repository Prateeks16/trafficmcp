package mcp

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/modelapi"
	"github.com/Prateeks16/trafficmcp/internal/store"
	"github.com/Prateeks16/trafficmcp/internal/summary"
)

// This file shows calls to language models. As events of a stream, a reply of ten
// words takes thousands of characters, so an agent gets it put together.

const partConversation = "conversation"

const (
	maxLastMessage = 1000 // how much of it get_request shows, in bytes
	maxReply       = 2000
)

// line is summary.Line with the tokens of a call to a model: "tokens=1200+56" is
// for the input and the output.
func (t *tools) line(s store.Session) string {
	line := summary.Line(s)
	if c, ok := t.models.Usage(s); ok && c.Usage != nil {
		line += fmt.Sprintf(" tokens=%d+%d", c.Usage.Input, c.Usage.Output)
	}
	return line
}

// writeModelCall writes a short form of a call, instead of the bodies.
func (t *tools) writeModelCall(out *strings.Builder, s store.Session, c modelapi.Call) {
	streamed := ""
	if c.Streamed {
		streamed = ", streamed"
	}
	fmt.Fprintf(out, "Call to a language model (%s%s), with %d messages and %d tools. %s\n",
		c.Format, streamed, len(c.Messages), len(c.Tools), describeUsage(c, t.models.PricesFrom()))
	for _, note := range c.Notes {
		fmt.Fprintln(out, note)
	}

	head := []string{"Model: " + cmp.Or(t.oneLine(s, c.Model), "not named") + ", " + t.oneLine(s, c.Provider)}
	if c.Error != "" {
		head = append(head, "Error of the API: "+t.oneLine(s, c.Error))
	}
	if c.StopReason != "" {
		head = append(head, "Stop reason: "+t.oneLine(s, c.StopReason))
	}
	text := strings.Join(head, "\n")
	if len(c.Messages) > 0 {
		last := c.Messages[len(c.Messages)-1]
		text += "\n\nLast message, from " + t.oneLine(s, last.Role) + ":\n" + t.short(s, last.Parts, maxLastMessage, false)
	}
	if len(c.Reply) > 0 {
		text += "\n\n" + "Reply:\n" + t.short(s, c.Reply, maxReply, brokeOff(c))
	}
	out.WriteString(captured(text))
	fmt.Fprintf(out, "Read the whole conversation with get_body(id=%d, part=%q), and what was really sent with the parts %q and %q.\n",
		s.ID, partConversation, partRequest, partResponse)

	// What could not be decoded is shown as for any other request.
	if len(c.Messages) == 0 {
		t.writeBody(out, s, partRequest)
	}
	if len(c.Reply) == 0 && c.Error == "" && s.Status != 0 {
		t.writeBody(out, s, partResponse)
	}
}

// inside returns what somebody said, without its secrets. All lines are indented,
// so that no text can pass a part of it off as another message.
//
// With cut, the text can end inside of a secret, see redact.Redactor.Cut.
func (t *tools) inside(s store.Session, text string, cut bool) string {
	return "    " + lineBreak.ReplaceAllString(t.mask(s).Cut(cut).Text(text), "\n    ")
}

// brokeOff reports whether a reply can end anywhere, such as at a limit of tokens.
// That is so for each reason to stop that is not known to be a normal end.
func brokeOff(c modelapi.Call) bool {
	switch c.StopReason {
	case "end_turn", "stop_sequence", "tool_use", // Anthropic
		"stop", "tool_calls", "completed": // OpenAI
		return false
	}
	return true
}

// oneLine is for names, which stand outside of the indented texts.
func (t *tools) oneLine(s store.Session, name string) string {
	return strings.Join(strings.Fields(t.mask(s).Text(name)), " ")
}

// short masks a text first and cuts it afterwards.
func (t *tools) short(s store.Session, parts []modelapi.Part, limit int, cut bool) string {
	text := t.inside(s, partsText(parts), cut)
	start, end := slice(text, 0, limit)
	if end < len(text) {
		return fmt.Sprintf("%s... (%s more)", start, summary.Size(int64(len(text)-end)))
	}
	return text
}

// describeUsage has only numbers and words of our own, so it can stand outside of
// the markers.
func describeUsage(c modelapi.Call, pricesFrom string) string {
	if c.Usage == nil {
		return "Tokens: not known."
	}
	u := c.Usage
	var cached, thinking []string
	if u.CacheRead > 0 {
		cached = append(cached, fmt.Sprintf("%d from the cache", u.CacheRead))
	}
	if u.CacheWrite > 0 {
		cached = append(cached, fmt.Sprintf("%d written to it", u.CacheWrite))
	}
	if u.Reasoning > 0 {
		thinking = append(thinking, fmt.Sprintf("%d for thinking", u.Reasoning))
	}
	text := fmt.Sprintf("Tokens: %d in%s, %d out%s.", u.Input, inBrackets(cached), u.Output, inBrackets(thinking))
	if c.Cost.Known {
		text += fmt.Sprintf(" About $%.4f at ", c.Cost.USD)
		if c.Cost.Own {
			text += "a price that the user has set."
		} else {
			text += "the list prices of " + pricesFrom + "."
		}
	} else {
		text += " Cost: not known."
	}
	if c.FirstToken > 0 {
		text += fmt.Sprintf(" First token after %d ms.", c.FirstToken.Milliseconds())
	}
	return text
}

func inBrackets(texts []string) string {
	if len(texts) == 0 {
		return ""
	}
	return " (" + strings.Join(texts, ", ") + ")"
}

// readConversation writes the whole call as text, for get_body.
func (t *tools) readConversation(s store.Session, c modelapi.Call) bodyView {
	var blocks []string
	addCut := func(title, text string, cut bool) { blocks = append(blocks, title+":\n"+t.inside(s, text, cut)) }
	add := func(title, text string) { addCut(title, text, false) }
	if c.System != "" {
		add("System prompt", c.System)
	}
	if len(c.Tools) > 0 {
		var names []string
		for _, tool := range c.Tools {
			names = append(names, tool.Name)
		}
		add("Tools offered (their descriptions are in the request body)", strings.Join(names, ", "))
	}
	for i, message := range c.Messages {
		add(fmt.Sprintf("Message %d, from %s", i+1, t.oneLine(s, message.Role)), partsText(message.Parts))
	}
	if c.Error != "" {
		add("Error of the API", c.Error)
	}
	if len(c.Reply) > 0 {
		addCut("Reply", partsText(c.Reply), brokeOff(c))
	}
	if c.StopReason != "" {
		add("Stop reason", c.StopReason)
	}
	var view bodyView
	view.IsText, view.MediaType = true, "text/plain"
	view.Text = strings.Join(blocks, "\n\n")
	view.Size = len(view.Text)
	return view
}

func partsText(parts []modelapi.Part) string {
	var lines []string
	for _, part := range parts {
		switch part.Kind {
		case modelapi.Text, modelapi.Other:
			lines = append(lines, part.Text)
		case modelapi.Thinking:
			lines = append(lines, "[thinking] "+cmp.Or(part.Text, "(the server does not show it)"))
		case modelapi.ToolCall:
			lines = append(lines, fmt.Sprintf("[calls the tool %s] %s", nameAndID(part), part.Text))
		case modelapi.ToolResult:
			word := "result"
			if part.Failed {
				word = "error"
			}
			lines = append(lines, fmt.Sprintf("[%s of the tool %s] %s", word, nameAndID(part), part.Text))
		}
	}
	return strings.Join(lines, "\n")
}

func nameAndID(part modelapi.Part) string {
	return strings.TrimSpace(part.Name + " " + part.ID)
}

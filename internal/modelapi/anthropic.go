package modelapi

import (
	"strings"
)

func readAnthropicRequest(c *Call, request object) {
	c.System = joinTexts(anthropicParts(request["system"]))
	for _, tool := range request.objects("tools") {
		// The tools that the server runs itself have a type instead of a description.
		c.Tools = append(c.Tools, Tool{Name: firstText(tool, "name", "type"), Description: tool.text("description")})
	}
	for _, message := range request.objects("messages") {
		c.Messages = append(c.Messages, Message{Role: message.text("role"), Parts: anthropicParts(message["content"])})
	}
}

func readAnthropicReply(c *Call, reply object) {
	c.Reply = anthropicParts(reply["content"])
	c.anthropicHead(reply)
	c.anthropicStop(reply)
	c.anthropicUsage(reply.object("usage"))
}

func (c *Call) anthropicHead(reply object) {
	if model := reply.text("model"); model != "" {
		c.Model = model
	}
}

func (c *Call) anthropicStop(reply object) {
	reason := reply.text("stop_reason")
	if reason == "" {
		return
	}
	c.StopReason = reason
	// Why the server did not want to answer, if it says so.
	details := reply.object("stop_details")
	if text := firstText(details, "explanation", "category"); text != "" {
		c.StopReason += ": " + text
	}
}

// anthropicUsage can run more than once for a stream, and later numbers replace
// the ones before: they are totals so far.
func (c *Call) anthropicUsage(usage object) {
	if usage == nil {
		return
	}
	if c.Usage == nil {
		c.Usage = &Usage{}
	}
	u := c.Usage
	fresh := u.Input - u.CacheRead - u.CacheWrite
	if usage.has("input_tokens") {
		fresh = usage.count("input_tokens")
	}
	if usage.has("cache_read_input_tokens") {
		u.CacheRead = usage.count("cache_read_input_tokens")
	}
	if usage.has("cache_creation_input_tokens") {
		u.CacheWrite = usage.count("cache_creation_input_tokens")
	}
	if written := usage.object("cache_creation"); written != nil {
		u.CacheWriteLong = written.count("ephemeral_1h_input_tokens")
	}
	u.Input = fresh + u.CacheRead + u.CacheWrite
	if usage.has("output_tokens") {
		u.Output = usage.count("output_tokens")
	}
	if details := usage.object("output_tokens_details"); details != nil {
		u.Reasoning = details.count("thinking_tokens")
	}
	if usage.has("service_tier") {
		u.tier = usage.text("service_tier")
	}
	if usage.text("speed") == "fast" {
		u.tier = "fast"
	}
	if usage.has("inference_geo") {
		u.onlyInOneRegion = usage.text("inference_geo") == "us"
	}
}

// anthropicParts reads the content of a message: a text, or a list of blocks.
func anthropicParts(content any) []Part {
	if text, ok := content.(string); ok {
		return []Part{{Kind: Text, Text: text}}
	}
	var parts []Part
	for _, block := range objectsIn(content) {
		parts = append(parts, anthropicPart(block))
	}
	return parts
}

func anthropicPart(block object) Part {
	kind := block.text("type")
	switch {
	case kind == "text":
		return Part{Kind: Text, Text: block.text("text")}
	case kind == "thinking" || kind == "redacted_thinking":
		return Part{Kind: Thinking, Text: block.text("thinking")}
	case strings.HasSuffix(kind, "tool_use"): // also server_tool_use and mcp_tool_use
		return Part{Kind: ToolCall, Name: block.text("name"), ID: block.text("id"), Text: compact(block["input"])}
	case strings.HasSuffix(kind, "tool_result"): // also web_search_tool_result and others
		return Part{Kind: ToolResult, ID: block.text("tool_use_id"), Text: resultText(block["content"]), Failed: block.isTrue("is_error")}
	default:
		return Part{Kind: Other, Text: describe(block)}
	}
}

// resultText is what a tool returned: a text, or a list of blocks.
func resultText(content any) string {
	blocks := objectsIn(content)
	if len(blocks) == 0 {
		return compact(content)
	}
	var texts []string
	for _, block := range blocks {
		if text := block.text("text"); text != "" {
			texts = append(texts, text)
		} else {
			texts = append(texts, describe(block))
		}
	}
	return strings.Join(texts, "\n")
}

// anthropicStream puts blocks together from content_block_delta events.
type anthropicStream struct {
	call    *Call
	blocks  map[int]int // from the index in the stream to the one in builders
	texts   []*strings.Builder
	parts   []Part
	stopped bool
}

func newAnthropicStream(c *Call) stream {
	return &anthropicStream{call: c, blocks: make(map[int]int)}
}

func (a *anthropicStream) add(event object) bool {
	switch event.text("type") {
	case "message_start":
		message := event.object("message")
		a.call.anthropicHead(message)
		a.call.anthropicUsage(message.object("usage"))
	case "content_block_start":
		a.start(event.index("index"), event.object("content_block"))
	case "content_block_delta":
		return a.delta(event.index("index"), event.object("delta"))
	case "message_delta":
		a.call.anthropicStop(event.object("delta"))
		a.call.anthropicUsage(event.object("usage"))
	case "message_stop":
		a.stopped = true
	}
	return false
}

func (a *anthropicStream) start(index int, block object) {
	if _, ok := a.blocks[index]; ok {
		return // a faulty stream; the first one has the text
	}
	part := anthropicPart(block)
	if part.Kind == ToolCall && len(block.object("input")) == 0 {
		part.Text = "" // it is "{}" here, and the real one follows in pieces
	}
	text := &strings.Builder{}
	text.WriteString(part.Text)
	a.blocks[index] = len(a.parts)
	a.parts, a.texts = append(a.parts, part), append(a.texts, text)
}

func (a *anthropicStream) delta(index int, delta object) bool {
	kind, text := Text, ""
	switch delta.text("type") {
	case "text_delta":
		text = delta.text("text")
	case "thinking_delta":
		kind, text = Thinking, delta.text("thinking")
	case "input_json_delta":
		kind, text = ToolCall, delta.text("partial_json")
	default:
		return false
	}
	at, ok := a.blocks[index]
	if !ok { // the start of this block is missing
		at = len(a.parts)
		a.blocks[index] = at
		a.parts, a.texts = append(a.parts, Part{Kind: kind}), append(a.texts, &strings.Builder{})
	}
	a.texts[at].WriteString(text)
	return text != ""
}

func (a *anthropicStream) end() bool {
	for i, text := range a.texts {
		a.parts[i].Text = text.String()
		if a.stopped && a.parts[i].Kind == ToolCall && a.parts[i].Text == "" {
			a.parts[i].Text = "{}" // a tool without arguments
		}
	}
	a.call.Reply = a.parts
	return a.stopped
}

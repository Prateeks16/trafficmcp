package modelapi

import (
	"slices"
	"strings"
)

func readResponsesRequest(c *Call, request object) {
	c.System = request.text("instructions")
	for _, tool := range request.objects("tools") {
		c.Tools = append(c.Tools, Tool{Name: firstText(tool, "name", "server_label", "type"), Description: tool.text("description")})
	}
	if text := request.text("input"); text != "" {
		c.addMessage("user", []Part{{Kind: Text, Text: text}})
	}
	for _, item := range request.objects("input") {
		role, parts := responsesItem(item)
		c.addMessage(role, parts)
	}
	if request.has("previous_response_id") || request.has("conversation") {
		c.note("The server knows the earlier part of this conversation. It is not in this request.")
	}
}

func readResponsesReply(c *Call, reply object) {
	if reply.text("object") != "response" && !reply.has("output") {
		return // such as an error
	}
	c.responsesHead(reply)
	c.Reply = responsesOutput(reply.objects("output"))
}

func responsesOutput(items []object) []Part {
	var parts []Part
	for _, item := range items {
		_, more := responsesItem(item)
		parts = append(parts, more...)
	}
	return parts
}

// responsesHead reads everything about a response except its output.
func (c *Call) responsesHead(reply object) {
	if model := reply.text("model"); model != "" {
		c.Model = model
	}
	if status := reply.text("status"); status != "in_progress" && status != "queued" {
		c.StopReason = status
	}
	if reason := reply.object("incomplete_details").text("reason"); reason != "" {
		c.StopReason += ": " + reason
	}
	usage := reply.object("usage")
	if usage == nil {
		return
	}
	input := usage.object("input_tokens_details")
	c.Usage = &Usage{
		Input:          usage.count("input_tokens"),
		Output:         usage.count("output_tokens"),
		CacheRead:      input.count("cached_tokens"),
		CacheWrite:     input.count("cache_write_tokens"),
		CacheWriteLong: input.object("cache_write_tokens_details").count("ttl_12h_tokens"),
		Reasoning:      usage.object("output_tokens_details").count("reasoning_tokens"),
		tier:           reply.text("service_tier"),
		isOpenAI:       true,
	}
}

// responsesItem reads one item of the input or the output, and says whose it is.
func responsesItem(item object) (role string, parts []Part) {
	kind := item.text("type")
	id := firstText(item, "call_id", "id")
	switch {
	case kind == "message" || (kind == "" && item.has("role")):
		return item.text("role"), responsesContent(item)
	case kind == "reasoning":
		texts := slices.Concat(item.objects("summary"), item.objects("content"))
		var all []string
		for _, part := range texts {
			all = append(all, part.text("text"))
		}
		return "assistant", []Part{{Kind: Thinking, Text: strings.Join(all, "\n\n")}}
	case strings.HasSuffix(kind, "_output"):
		return "tool", []Part{{Kind: ToolResult, ID: id, Name: item.text("name"), Text: resultText(firstValue(item, "output", "result"))}}
	case strings.HasSuffix(kind, "_call"):
		return "assistant", responsesCall(item, id)
	default:
		return "", []Part{{Kind: Other, Text: describe(item)}}
	}
}

// responsesCall reads a call of a tool. Every kind of tool has its own field for
// what it gets. If the server runs the tool itself, the result is there too.
func responsesCall(item object, id string) []Part {
	name := item.text("name")
	if name == "" {
		name = strings.TrimSuffix(item.text("type"), "_call") // such as web_search
	}
	input := firstValue(item, "arguments", "input", "action", "actions", "operation", "code", "queries")
	parts := []Part{{Kind: ToolCall, ID: id, Name: name, Text: compact(input)}}
	if failure := errorText(item); failure != "" {
		parts = append(parts, Part{Kind: ToolResult, ID: id, Name: name, Text: failure, Failed: true})
	} else if item.has("output") {
		parts = append(parts, Part{Kind: ToolResult, ID: id, Name: name, Text: resultText(item["output"])})
	}
	return parts
}

// firstValue returns the first of these fields that is there.
func firstValue(o object, names ...string) any {
	for _, name := range names {
		if o.has(name) {
			return o[name]
		}
	}
	return nil
}

func responsesContent(message object) []Part {
	if text := message.text("content"); text != "" {
		return []Part{{Kind: Text, Text: text}}
	}
	var parts []Part
	for _, block := range message.objects("content") {
		if text := firstText(block, "text", "refusal"); text != "" {
			parts = append(parts, Part{Kind: Text, Text: text})
		} else if !block.has("text") {
			parts = append(parts, Part{Kind: Other, Text: describe(block)})
		}
	}
	return parts
}

// responsesStream gathers the output items. An item comes whole when it is done.
// If the stream breaks off before that, there are only the pieces of its text.
type responsesStream struct {
	call    *Call
	items   map[int]*responsesPiece
	order   []*responsesPiece
	final   []object // the output that came with the last event
	stopped bool
}

type responsesPiece struct {
	item object
	done bool
	kind string // of the text
	text strings.Builder
}

func newResponsesStream(c *Call) stream {
	return &responsesStream{call: c, items: make(map[int]*responsesPiece)}
}

func (r *responsesStream) add(event object) bool {
	kind := event.text("type")
	if reply := event.object("response"); reply != nil {
		r.call.responsesHead(reply)
		if text := errorText(reply); text != "" {
			r.call.Error = text
		}
		r.final = reply.objects("output")
	}
	switch kind {
	case "response.completed", "response.incomplete", "response.failed":
		r.stopped = true
	case "error":
		r.call.Error = strings.Trim(event.text("code")+": "+event.text("message"), ": ")
	case "response.output_item.added", "response.output_item.done":
		piece := r.piece(event.index("output_index"))
		piece.item = event.object("item")
		piece.done = kind == "response.output_item.done"
	default:
		return r.addText(event, kind)
	}
	return false
}

// addText adds the "delta" of an event to the item that it belongs to.
func (r *responsesStream) addText(event object, kind string) bool {
	name, isDelta := strings.CutSuffix(kind, ".delta")
	if !isDelta {
		return false
	}
	var part string
	switch name {
	case "response.output_text", "response.refusal":
		part = Text
	case "response.reasoning_summary_text", "response.reasoning_text":
		part = Thinking
	case "response.function_call_arguments", "response.custom_tool_call_input", "response.mcp_call_arguments":
		part = ToolCall
	default:
		return false
	}
	piece := r.piece(event.index("output_index"))
	piece.kind = part
	piece.text.WriteString(event.text("delta"))
	return event.text("delta") != ""
}

func (r *responsesStream) piece(index int) *responsesPiece {
	piece := r.items[index]
	if piece == nil {
		piece = &responsesPiece{}
		r.items[index] = piece
		r.order = append(r.order, piece)
	}
	return piece
}

func (r *responsesStream) end() bool {
	// Some servers leave the output out of the last event.
	if r.stopped && len(r.final) > 0 {
		r.call.Reply = responsesOutput(r.final)
		return true
	}
	for _, piece := range r.order {
		if piece.done || piece.text.Len() == 0 {
			_, parts := responsesItem(piece.item)
			if piece.item == nil || (!piece.done && len(parts) == 1 && parts[0].Text == "") {
				continue // it has only begun
			}
			r.call.Reply = append(r.call.Reply, parts...)
			continue
		}
		r.call.Reply = append(r.call.Reply, Part{
			Kind: piece.kind, Text: piece.text.String(), Name: piece.item.text("name"), ID: firstText(piece.item, "call_id", "id"),
		})
	}
	return r.stopped
}

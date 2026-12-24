package modelapi

import (
	"slices"
	"strings"
)

func readChatRequest(c *Call, request object) {
	for _, tool := range slices.Concat(request.objects("tools"), request.objects("functions")) {
		about := tool // "functions" is the old name, with one level less
		for _, kind := range []string{"function", "custom"} {
			if inner := tool.object(kind); inner != nil {
				about = inner
			}
		}
		c.Tools = append(c.Tools, Tool{Name: firstText(about, "name", "type"), Description: about.text("description")})
	}
	for _, message := range request.objects("messages") {
		c.addMessage(message.text("role"), chatParts(message))
	}
}

// addMessage adds a step of the conversation. The instructions at its start are
// the system prompt, and later ones stay where they are.
func (c *Call) addMessage(role string, parts []Part) {
	if len(c.Messages) == 0 && (role == "system" || role == "developer") {
		c.System = strings.TrimPrefix(c.System+"\n\n"+joinTexts(parts), "\n\n")
		return
	}
	c.Messages = append(c.Messages, Message{Role: role, Parts: parts})
}

// chatParts reads a message of a request or a reply.
func chatParts(message object) []Part {
	if role := message.text("role"); role == "tool" || role == "function" {
		return []Part{{Kind: ToolResult, ID: message.text("tool_call_id"), Name: message.text("name"), Text: resultText(message["content"])}}
	}
	var parts []Part
	if thinking := chatThinking(message); thinking != "" {
		parts = append(parts, Part{Kind: Thinking, Text: thinking})
	}
	if text := message.text("content"); text != "" {
		parts = append(parts, Part{Kind: Text, Text: text})
	}
	for _, block := range message.objects("content") {
		if text := firstText(block, "text", "refusal"); text != "" {
			parts = append(parts, Part{Kind: Text, Text: text})
		} else {
			parts = append(parts, Part{Kind: Other, Text: describe(block)})
		}
	}
	if refusal := message.text("refusal"); refusal != "" {
		parts = append(parts, Part{Kind: Text, Text: refusal})
	}
	if transcript := message.object("audio").text("transcript"); transcript != "" {
		parts = append(parts, Part{Kind: Text, Text: transcript})
	}
	for _, call := range message.objects("tool_calls") {
		parts = append(parts, chatToolCall(call))
	}
	if call := message.object("function_call"); call != nil { // the old form
		parts = append(parts, Part{Kind: ToolCall, Name: call.text("name"), Text: call.text("arguments")})
	}
	return parts
}

// chatThinking is not in the API of OpenAI. Servers that speak its format have
// different names for it: DeepSeek, LM Studio and OpenRouter.
func chatThinking(message object) string {
	if text := firstText(message, "reasoning_content", "reasoning"); text != "" {
		return text
	}
	var out strings.Builder
	for _, detail := range message.objects("reasoning_details") {
		out.WriteString(firstText(detail, "text", "summary"))
	}
	return out.String()
}

func chatToolCall(call object) Part {
	part := Part{Kind: ToolCall, ID: call.text("id")}
	if custom := call.object("custom"); custom != nil {
		part.Name, part.Text = custom.text("name"), custom.text("input")
	} else {
		function := call.object("function")
		part.Name, part.Text = function.text("name"), compact(function["arguments"])
	}
	return part
}

func readChatReply(c *Call, reply object) {
	c.chatHead(reply)
	choices := reply.objects("choices")
	if len(choices) == 0 {
		return
	}
	c.Reply = chatParts(choices[0].object("message"))
	c.StopReason = choices[0].text("finish_reason")
	if len(choices) > 1 {
		c.note("The server sent several replies to choose from. This is the first one.")
	}
}

func (c *Call) chatHead(reply object) {
	if model := reply.text("model"); model != "" {
		c.Model = model
	}
	usage := reply.object("usage")
	if usage == nil {
		return
	}
	prompt, output := usage.object("prompt_tokens_details"), usage.object("completion_tokens_details")
	c.Usage = &Usage{
		Input:      usage.count("prompt_tokens"),
		Output:     usage.count("completion_tokens"),
		CacheRead:  prompt.count("cached_tokens"),
		CacheWrite: prompt.count("cache_write_tokens"),
		Reasoning:  output.count("reasoning_tokens"),
		tier:       reply.text("service_tier"),
		isOpenAI:   true,
	}
	if usage.has("prompt_cache_hit_tokens") { // DeepSeek
		c.Usage.CacheRead = usage.count("prompt_cache_hit_tokens")
	}
}

// chatStream puts a message together from the "delta" of each chunk.
type chatStream struct {
	call           *Call
	thinking, text strings.Builder
	tools          []*chatToolStream
	newest         map[int]*chatToolStream // the last call with each index
	several        bool
	stopped        bool
	tier           string
}

type chatToolStream struct {
	part      Part
	arguments strings.Builder
}

func newChatStream(c *Call) stream {
	return &chatStream{call: c, newest: make(map[int]*chatToolStream)}
}

func (s *chatStream) add(chunk object) bool {
	// Only one chunk has the usage, and another one can have the tier.
	if tier := chunk.text("service_tier"); tier != "" {
		s.tier = tier
	}
	s.call.chatHead(chunk)
	found := false
	for _, choice := range chunk.objects("choices") {
		if choice.index("index") > 0 {
			s.several = true
			continue
		}
		if reason := choice.text("finish_reason"); reason != "" {
			s.call.StopReason, s.stopped = reason, true
		}
		found = s.delta(choice.object("delta")) || found
	}
	return found
}

func (s *chatStream) delta(delta object) bool {
	thinking := chatThinking(delta)
	text := delta.text("content") + delta.text("refusal") + delta.object("audio").text("transcript")
	s.thinking.WriteString(thinking)
	s.text.WriteString(text)
	calls := delta.objects("tool_calls")
	for _, call := range calls {
		s.addTool(call.index("index"), chatToolCall(call))
	}
	if call := delta.object("function_call"); call != nil {
		s.addTool(0, Part{Name: call.text("name"), Text: call.text("arguments")})
		return true
	}
	return thinking != "" || text != "" || len(calls) > 0
}

// addTool adds a piece of a tool call. Only the first piece has its name and ID.
func (s *chatStream) addTool(index int, piece Part) {
	tool := s.newest[index]
	// Some servers send every call whole, and all with the index 0.
	if tool == nil || (piece.ID != "" && tool.part.ID != "" && piece.ID != tool.part.ID) {
		tool = &chatToolStream{part: Part{Kind: ToolCall}}
		s.newest[index] = tool
		s.tools = append(s.tools, tool)
	}
	if piece.ID != "" {
		tool.part.ID = piece.ID
	}
	if piece.Name != "" {
		tool.part.Name = piece.Name
	}
	tool.arguments.WriteString(piece.Text)
}

func (s *chatStream) end() bool {
	if s.thinking.Len() > 0 {
		s.call.Reply = append(s.call.Reply, Part{Kind: Thinking, Text: s.thinking.String()})
	}
	if s.text.Len() > 0 {
		s.call.Reply = append(s.call.Reply, Part{Kind: Text, Text: s.text.String()})
	}
	for _, tool := range s.tools {
		tool.part.Text = tool.arguments.String()
		s.call.Reply = append(s.call.Reply, tool.part)
	}
	if s.call.Usage != nil && s.tier != "" {
		s.call.Usage.tier = s.tier
	}
	if s.several {
		s.call.note("The server sent several replies to choose from. This is the first one.")
	}
	if s.stopped && s.call.Usage == nil && s.call.Error == "" {
		s.call.note("The reply has no token counts. A program gets them from most servers if it asks with stream_options.include_usage.")
	}
	return s.stopped
}

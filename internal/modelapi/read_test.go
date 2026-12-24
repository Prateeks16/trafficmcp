package modelapi

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

const (
	messagesURL  = "https://api.anthropic.com/v1/messages"
	chatURL      = "https://api.openai.com/v1/chat/completions"
	responsesURL = "https://api.openai.com/v1/responses"
)

func session(url, request, reply string) store.Session {
	kind := "application/json"
	if strings.HasPrefix(reply, "event:") || strings.HasPrefix(reply, "data:") {
		kind = "text/event-stream; charset=utf-8"
	}
	return store.Session{
		Method: "POST", URL: url, Status: 200,
		RequestHeader:  http.Header{"Content-Type": {"application/json"}},
		ResponseHeader: http.Header{"Content-Type": {kind}},
		RequestBody:    []byte(request), RequestSize: int64(len(request)),
		ResponseBody: []byte(reply), ResponseSize: int64(len(reply)),
	}
}

func read(t *testing.T, s store.Session) Call {
	t.Helper()
	c, ok := Read(s, NewPrices())
	if !ok {
		t.Fatalf("%s is not taken for a call to a model", s.URL)
	}
	return c
}

// check compares two values, and shows both if they differ.
func check(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

const anthropicRequest = `{
	"model": "claude-opus-5-6", "max_tokens": 1024, "stream": true,
	"system": [{"type": "text", "text": "Be brief."}, {"type": "text", "text": "Use tools.", "cache_control": {"type": "ephemeral"}}],
	"tools": [
		{"name": "get_weather", "description": "The weather of a city", "input_schema": {"type": "object"}},
		{"type": "web_search_20260318", "name": "web_search"}
	],
	"messages": [
		{"role": "user", "content": "How is the weather?"},
		{"role": "assistant", "content": [
			{"type": "thinking", "thinking": "", "signature": "abc"},
			{"type": "text", "text": "Where?"},
			{"type": "tool_use", "id": "toolu_1", "name": "get_weather", "input": {"city": "<Paris>"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_1", "is_error": true, "content": [{"type": "text", "text": "no such city"}]},
			{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "AAAA"}}
		]}
	]
}`

func TestAnthropicRequest(t *testing.T) {
	c := read(t, session(messagesURL, anthropicRequest, `{"type":"message","content":[]}`))
	check(t, "format", []string{c.Format, c.Provider, c.Model}, []string{"Anthropic Messages", "Anthropic", "claude-opus-5-6"})
	check(t, "system", c.System, "Be brief.\n\nUse tools.")
	check(t, "tools", c.Tools, []Tool{{"get_weather", "The weather of a city"}, {"web_search", ""}})
	check(t, "messages", c.Messages, []Message{
		{"user", []Part{{Kind: Text, Text: "How is the weather?"}}},
		{"assistant", []Part{
			{Kind: Thinking},
			{Kind: Text, Text: "Where?"},
			{Kind: ToolCall, ID: "toolu_1", Name: "get_weather", Text: `{"city":"<Paris>"}`},
		}},
		{"user", []Part{
			{Kind: ToolResult, ID: "toolu_1", Text: "no such city", Failed: true},
			{Kind: Other, Text: "[image, image/png, about 0 KB]"},
		}},
	})
	check(t, "notes", c.Notes, []string(nil))
}

// From the examples of the documentation, with more kinds of tokens.
const anthropicEvents = `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-opus-5-6","stop_sequence":null,"usage":{"input_tokens":472,"cache_read_input_tokens":10000,"cache_creation_input_tokens":3000,"cache_creation":{"ephemeral_5m_input_tokens":1000,"ephemeral_1h_input_tokens":2000},"output_tokens":2,"service_tier":"standard","inference_geo":"global"},"content":[],"stop_reason":null}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}

event: ping
data: {"type": "ping"}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Two "}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"steps."}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"EqQB"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: content_block_start
data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Okay"}}

event: content_block_delta
data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":", let's check."}}

event: content_block_stop
data: {"type":"content_block_stop","index":1}

event: content_block_start
data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"get_weather","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"location\":"}}

event: content_block_delta
data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":" \"Paris\"}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":2}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":89,"output_tokens_details":{"thinking_tokens":40}}}

event: message_stop
data: {"type":"message_stop"}

`

var anthropicParsed = []Part{
	{Kind: Thinking, Text: "Two steps."},
	{Kind: Text, Text: "Okay, let's check."},
	{Kind: ToolCall, ID: "toolu_1", Name: "get_weather", Text: `{"location": "Paris"}`},
}

func TestAnthropicStream(t *testing.T) {
	c := read(t, session(messagesURL, anthropicRequest, anthropicEvents))
	check(t, "reply", c.Reply, anthropicParsed)
	check(t, "stop reason", c.StopReason, "tool_use")
	check(t, "usage", *c.Usage, Usage{Input: 13472, Output: 89, CacheRead: 10000, CacheWrite: 3000, CacheWriteLong: 2000, Reasoning: 40, tier: "standard"})
	check(t, "notes", c.Notes, []string(nil))
	if !c.Streamed {
		t.Error("it does not say that this was a stream")
	}
	// 472 at $4, 10,000 at $0.20, 1,000 at $5, 2,000 at $8 and 89 at $20.
	checkCost(t, c.Cost, (472*4+10000*0.2+1000*5+2000*8+89*20)/1e6)
}

func checkCost(t *testing.T, got Cost, want float64) {
	t.Helper()
	if !got.Known || got.USD < want-1e-9 || got.USD > want+1e-9 {
		t.Errorf("cost = %+v, want %f", got, want)
	}
}

func TestAnthropicReply(t *testing.T) {
	c := read(t, session(messagesURL, `{"model":"claude-opus-5-6","messages":[]}`, `{
		"type": "message", "role": "assistant", "model": "claude-opus-5-6",
		"content": [
			{"type": "redacted_thinking", "data": "xyz"},
			{"type": "server_tool_use", "id": "s1", "name": "web_search", "input": {"query": "x"}},
			{"type": "web_search_tool_result", "tool_use_id": "s1", "content": [{"type": "web_search_result", "title": "A page", "url": "https://a.example", "encrypted_content": "e"}]},
			{"type": "text", "text": "Done."}
		],
		"stop_reason": "refusal", "stop_details": {"type": "refusal", "category": "cyber", "explanation": "Not this."},
		"usage": {"input_tokens": 10, "output_tokens": 5, "speed": "fast"}
	}`))
	check(t, "reply", c.Reply, []Part{
		{Kind: Thinking},
		{Kind: ToolCall, ID: "s1", Name: "web_search", Text: `{"query":"x"}`},
		{Kind: ToolResult, ID: "s1", Text: "[web_search_result, A page, https://a.example]"},
		{Kind: Text, Text: "Done."},
	})
	check(t, "stop reason", c.StopReason, "refusal: Not this.")
	checkCost(t, c.Cost, 2*(10*4+5*20)/1e6) // fast mode costs twice as much
}

const chatRequest = `{
	"model": "gpt-5.4", "stream": true,
	"tools": [{"type": "function", "function": {"name": "look_up", "description": "Finds things"}}],
	"messages": [
		{"role": "system", "content": "You help."},
		{"role": "developer", "content": [{"type": "text", "text": "Be brief."}]},
		{"role": "user", "content": [{"type": "text", "text": "What is this?"}, {"type": "image_url", "image_url": {"url": "https://a.example/cat.png"}}]},
		{"role": "assistant", "content": null, "tool_calls": [{"id": "call_1", "type": "function", "function": {"name": "look_up", "arguments": "{\"q\":\"cat\"}"}}]},
		{"role": "tool", "tool_call_id": "call_1", "content": "a cat"},
		{"role": "system", "content": "Hurry."}
	]
}`

func TestChatRequest(t *testing.T) {
	c := read(t, session(chatURL, chatRequest, `{"choices":[]}`))
	check(t, "system", c.System, "You help.\n\nBe brief.")
	check(t, "tools", c.Tools, []Tool{{"look_up", "Finds things"}})
	check(t, "messages", c.Messages, []Message{
		{"user", []Part{{Kind: Text, Text: "What is this?"}, {Kind: Other, Text: "[image, https://a.example/cat.png]"}}},
		{"assistant", []Part{{Kind: ToolCall, ID: "call_1", Name: "look_up", Text: `{"q":"cat"}`}}},
		{"tool", []Part{{Kind: ToolResult, ID: "call_1", Text: "a cat"}}},
		{"system", []Part{{Kind: Text, Text: "Hurry."}}},
	})
}

const chatChunks = `data: {"id":"c","object":"chat.completion.chunk","model":"gpt-5.4-2026-03-05","service_tier":"flex","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}

data: {"id":"c","choices":[{"index":0,"delta":{"reasoning_content":"Hm."},"finish_reason":null}]}

: a comment

data: {"id":"c","choices":[{"index":0,"delta":{"content":"Hel"},"finish_reason":null}]}

data: {"id":"c","choices":[{"index":0,"delta":{"content":"lo"},"finish_reason":null}]}

data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"look_up","arguments":""}}]},"finish_reason":null}]}

data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_2","type":"function","function":{"name":"stop","arguments":"{}"}}]},"finish_reason":null}]}

data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"q\":"}}]},"finish_reason":null}]}

data: {"id":"c","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1}"}}]},"finish_reason":null}]}

data: {"id":"c","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: {"id":"c","choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":50,"total_tokens":1050,"prompt_tokens_details":{"cached_tokens":600},"completion_tokens_details":{"reasoning_tokens":20}}}

data: [DONE]

`

func TestChatStream(t *testing.T) {
	c := read(t, session(chatURL, chatRequest, chatChunks))
	check(t, "reply", c.Reply, []Part{
		{Kind: Thinking, Text: "Hm."},
		{Kind: Text, Text: "Hello"},
		{Kind: ToolCall, ID: "call_1", Name: "look_up", Text: `{"q":1}`},
		{Kind: ToolCall, ID: "call_2", Name: "stop", Text: "{}"},
	})
	check(t, "model", c.Model, "gpt-5.4-2026-03-05")
	check(t, "stop reason", c.StopReason, "tool_calls")
	check(t, "usage", *c.Usage, Usage{Input: 1000, Output: 50, CacheRead: 600, Reasoning: 20, tier: "flex", isOpenAI: true})
	check(t, "notes", c.Notes, []string(nil))
	// The cached tokens are a part of the 1,000. Flex costs half of it.
	checkCost(t, c.Cost, 0.5*(400*2.5+600*0.25+50*15)/1e6)
}

func TestChatReply(t *testing.T) {
	c := read(t, session("http://localhost:11434/v1/chat/completions", `{"model":"llama","messages":[]}`, `{
		"object": "chat.completion", "model": "llama",
		"choices": [
			{"index": 0, "message": {"role": "assistant", "content": "Hi", "refusal": null, "reasoning": "Greet."}, "finish_reason": "stop"},
			{"index": 1, "message": {"role": "assistant", "content": "Ho"}, "finish_reason": "stop"}
		],
		"usage": {"prompt_tokens": 19, "completion_tokens": 10}
	}`))
	check(t, "reply", c.Reply, []Part{{Kind: Thinking, Text: "Greet."}, {Kind: Text, Text: "Hi"}})
	check(t, "provider", c.Provider, "a server on this machine")
	check(t, "cost", c.Cost, Cost{Why: "no list price for this model"})
	if len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "several replies") {
		t.Errorf("notes = %q", c.Notes)
	}
}

const responsesRequest = `{
	"model": "gpt-6.2-sol", "instructions": "You help.", "stream": true, "previous_response_id": "resp_0",
	"tools": [{"type": "function", "name": "look_up", "description": "Finds things"}, {"type": "web_search"}],
	"input": [
		{"role": "user", "content": "Hello!"},
		{"type": "message", "role": "user", "content": [{"type": "input_text", "text": "And this?"}, {"type": "input_image", "image_url": "data:image/png;base64,AAAA"}]},
		{"type": "reasoning", "id": "rs_1", "summary": [{"type": "summary_text", "text": "Think."}], "encrypted_content": "x"},
		{"type": "function_call", "call_id": "call_1", "name": "look_up", "arguments": "{\"q\":1}"},
		{"type": "function_call_output", "call_id": "call_1", "output": "found"}
	]
}`

func TestResponsesRequest(t *testing.T) {
	c := read(t, session(responsesURL, responsesRequest, `{"object":"response","output":[]}`))
	check(t, "system", c.System, "You help.")
	check(t, "tools", c.Tools, []Tool{{"look_up", "Finds things"}, {"web_search", ""}})
	check(t, "messages", c.Messages, []Message{
		{"user", []Part{{Kind: Text, Text: "Hello!"}}},
		{"user", []Part{{Kind: Text, Text: "And this?"}, {Kind: Other, Text: "[image, about 0 KB]"}}},
		{"assistant", []Part{{Kind: Thinking, Text: "Think."}}},
		{"assistant", []Part{{Kind: ToolCall, ID: "call_1", Name: "look_up", Text: `{"q":1}`}}},
		{"tool", []Part{{Kind: ToolResult, ID: "call_1", Text: "found"}}},
	})
	if len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "earlier part") {
		t.Errorf("notes = %q", c.Notes)
	}

	short := read(t, session(responsesURL, `{"model":"gpt-6.2-sol","input":"Hello!"}`, `{}`))
	check(t, "input as a text", short.Messages, []Message{{"user", []Part{{Kind: Text, Text: "Hello!"}}}})
}

const responsesStart = `event: response.created
data: {"type":"response.created","response":{"id":"r","object":"response","status":"in_progress","error":null,"model":"gpt-6.2-sol","output":[],"usage":null},"sequence_number":0}

event: response.output_item.added
data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_1","type":"message","status":"in_progress","role":"assistant","content":[]}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"Hi "}

event: response.output_text.delta
data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"there"}

`

const responsesEnd = `event: response.output_item.done
data: {"type":"response.output_item.done","output_index":0,"item":{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Hi there"}]}}

event: response.output_item.done
data: {"type":"response.output_item.done","output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"look_up","arguments":"{}"}}

event: response.incomplete
data: {"type":"response.incomplete","response":{"id":"r","object":"response","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"error":null,"model":"gpt-6.2-sol","output":OUTPUT,"service_tier":"default","usage":{"input_tokens":12000,"input_tokens_details":{"cached_tokens":4000,"cache_write_tokens":7000,"cache_write_tokens_details":{"ttl_30m_tokens":5000,"ttl_12h_tokens":2000}},"output_tokens":100,"output_tokens_details":{"reasoning_tokens":30},"total_tokens":12100}}}

`

func TestResponsesStream(t *testing.T) {
	whole := `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Hi there"}]},{"type":"function_call","call_id":"call_1","name":"look_up","arguments":"{}"}]`
	// Some servers leave the output out of the last event.
	for _, output := range []string{whole, "[]"} {
		c := read(t, session(responsesURL, responsesRequest, responsesStart+strings.ReplaceAll(responsesEnd, "OUTPUT", output)))
		check(t, "reply", c.Reply, []Part{{Kind: Text, Text: "Hi there"}, {Kind: ToolCall, ID: "call_1", Name: "look_up", Text: "{}"}})
		check(t, "stop reason", c.StopReason, "incomplete: max_output_tokens")
		check(t, "usage", *c.Usage, Usage{Input: 12000, Output: 100, CacheRead: 4000, CacheWrite: 7000, CacheWriteLong: 2000, Reasoning: 30, tier: "default", isOpenAI: true})
		checkCost(t, c.Cost, (1000*2+4000*0.1+5000*2.5+2000*5+100*10)/1e6)
	}
}

func TestResponsesReply(t *testing.T) {
	c := read(t, session(responsesURL, `{"model":"gpt-6.2-sol","input":"x"}`, `{"object":"response","status":"completed","error":null,"model":"gpt-6.2-sol",
		"output":[
			{"type":"reasoning","summary":[]},
			{"type":"web_search_call","id":"ws_1","action":{"type":"search","query":"x"}},
			{"type":"mcp_call","id":"mcp_1","name":"roll","arguments":"{}","output":"6"},
			{"type":"mcp_call","id":"mcp_2","name":"roll","arguments":"{}","error":"broken"},
			{"type":"message","role":"assistant","content":[{"type":"refusal","refusal":"No."}]}
		]}`))
	check(t, "reply", c.Reply, []Part{
		{Kind: Thinking},
		{Kind: ToolCall, ID: "ws_1", Name: "web_search", Text: `{"query":"x","type":"search"}`},
		{Kind: ToolCall, ID: "mcp_1", Name: "roll", Text: "{}"},
		{Kind: ToolResult, ID: "mcp_1", Name: "roll", Text: "6"},
		{Kind: ToolCall, ID: "mcp_2", Name: "roll", Text: "{}"},
		{Kind: ToolResult, ID: "mcp_2", Name: "roll", Text: "broken", Failed: true},
		{Kind: Text, Text: "No."},
	})
	check(t, "usage", c.Usage, (*Usage)(nil))
	check(t, "cost", c.Cost, Cost{})
}

// A stream that breaks off shows what there is, wherever that happens.
func TestBrokenStreams(t *testing.T) {
	for _, tt := range []struct{ name, url, events, until, want string }{
		{"Anthropic", messagesURL, anthropicEvents, `let's`, "Okay"},
		{"Chat", chatURL, chatChunks, `"lo"`, "Hel"},
		{"Responses", responsesURL, responsesStart, `"there"`, "Hi "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cut, _, _ := strings.Cut(tt.events, tt.until)
			request := `{"model":"m","messages":[],"input":""}`
			c := read(t, session(tt.url, request, cut))
			if len(c.Reply) == 0 || c.Reply[len(c.Reply)-1].Text != tt.want {
				t.Errorf("reply = %+v, want %q at its end", c.Reply, tt.want)
			}
			if len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "broke off") {
				t.Errorf("notes = %q", c.Notes)
			}
			for size := range len(tt.events) {
				read(t, session(tt.url, request, tt.events[:size]))
			}
		})
	}
}

func TestErrors(t *testing.T) {
	for _, tt := range []struct{ name, url, reply, want string }{
		{"Anthropic", messagesURL, `{"type":"error","error":{"type":"not_found_error","message":"no such model"},"request_id":"r"}`, "not_found_error: no such model"},
		{"Anthropic stream", messagesURL, "event: error\ndata: {\"type\": \"error\", \"error\": {\"type\": \"overloaded_error\", \"message\": \"Overloaded\"}}\n\n", "overloaded_error: Overloaded"},
		{"OpenAI", chatURL, `{"error":{"message":"bad key","type":null,"param":null,"code":"invalid_api_key"}}`, "invalid_api_key: bad key"},
		{"OpenRouter stream", chatURL, `data: {"error":{"code":502,"message":"Provider disconnected"},"choices":[{"index":0,"delta":{"content":""},"finish_reason":"error"}]}` + "\n\n", "Provider disconnected"},
		{"a text", chatURL, `{"error":"model not found"}`, "model not found"},
		{"Responses", responsesURL, `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"Oops"}}}` + "\n\n", "server_error: Oops"},
		{"Responses event", responsesURL, `data: {"type":"error","code":"ERR","message":"Something","param":null}` + "\n\n", "ERR: Something"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := read(t, session(tt.url, `{"model":"m","messages":[],"input":""}`, tt.reply))
			check(t, "error", c.Error, tt.want)
			check(t, "notes", c.Notes, []string(nil))
		})
	}
}

func TestIs(t *testing.T) {
	const chat = `{"model":"m","messages":[]}`
	for _, tt := range []struct {
		method, url, body string
		want              bool
	}{
		{"POST", messagesURL + "?beta=true", chat, true},
		{"POST", "http://127.0.0.1:1234/v1/chat/completions/", chat, true},
		{"POST", "https://x.openai.azure.com/openai/deployments/mine/chat/completions?api-version=1", `{"messages":[]}`, true},
		{"POST", "https://openrouter.ai/api/v1/responses", `{"model":"m","input":"x"}`, true},
		{"POST", messagesURL + "/count_tokens", chat, false},
		{"POST", messagesURL + "/batches", chat, false},
		{"GET", messagesURL, chat, false},
		{"POST", "https://chat.example/rooms/4/messages", `{"text":"hello"}`, false},
		{"POST", "https://forms.example/responses", `{"input":"yes"}`, false},
		{"POST", messagesURL, `["model","messages"]`, false},
		{"POST", messagesURL, `{"messages":["` + strings.Repeat("x", 100_000) + `"],"model":"m"}`, true},
		{"POST", messagesURL, `{"text":"` + strings.Repeat("x", 100_000) + `"}`, false},
		{"POST", messagesURL, "", false},
		// Of a very long one, only the start is looked at.
		{"POST", messagesURL, `{"messages":["` + strings.Repeat("x", maxPeek) + `"],"model":"m"}`, true},
		{"POST", messagesURL, `{"model":"m","system":"` + strings.Repeat("x", maxPeek) + `","messages":[]}`, true},
		{"POST", messagesURL, `{"text":"` + strings.Repeat("x", maxPeek) + `"}`, false},
		{"POST", messagesURL, "--x\r\nContent-Disposition: form-data; name=\"messages\"\r\n\r\n" + strings.Repeat("x", maxPeek), false},
		{"POST", chatURL, `{"text":"` + strings.Repeat("x", maxPeek) + `"}`, false},
	} {
		s := session(tt.url, tt.body, "{}")
		s.Method = tt.method
		if got := Is(s); got != tt.want {
			t.Errorf("Is(%s %s %.60s) = %v, want %v", tt.method, tt.url, tt.body, got, tt.want)
		}
		if _, got := Read(s, NewPrices()); got != tt.want {
			t.Errorf("Read(%s %s %.60s) = %v, want %v", tt.method, tt.url, tt.body, got, tt.want)
		}
	}
}

func TestCompressed(t *testing.T) {
	zip := func(text string) []byte {
		var out bytes.Buffer
		w := gzip.NewWriter(&out)
		w.Write([]byte(text))
		w.Close()
		return out.Bytes()
	}
	s := session(messagesURL, "", anthropicEvents)
	s.RequestBody, s.ResponseBody = zip(anthropicRequest), zip(anthropicEvents)
	s.RequestHeader.Set("Content-Encoding", "gzip")
	s.ResponseHeader.Set("Content-Encoding", "gzip")
	s.Arrivals = []store.Arrival{{End: 1e6, After: time.Second}}
	c := read(t, s)
	check(t, "reply", c.Reply, anthropicParsed)
	check(t, "system", c.System, "Be brief.\n\nUse tools.")
	check(t, "first token", c.FirstToken, time.Duration(0)) // the pieces are of the compressed text
}

func TestFirstToken(t *testing.T) {
	s := session(messagesURL, anthropicRequest, anthropicEvents)
	first := int64(strings.Index(anthropicEvents, "Two "))
	s.Arrivals = []store.Arrival{
		{End: first - 100, After: time.Second}, // the events before it
		{End: first + 500, After: 3 * time.Second},
		{End: int64(len(anthropicEvents)), After: 9 * time.Second},
	}
	check(t, "first token", read(t, s).FirstToken, 3*time.Second)
}

func TestWhatCannotBeDecoded(t *testing.T) {
	const good = `{"model":"m","messages":[]}`
	big := session(messagesURL, good, `{}`)
	big.RequestBody = append([]byte(`{"model":"m","messages":[],"x":"`), bytes.Repeat([]byte("x"), maxBody)...)
	image := session(messagesURL, good, "x")
	image.ResponseHeader.Set("Content-Type", "image/png")
	for _, tt := range []struct {
		name string
		s    store.Session
		want string
	}{
		{"cut", session(messagesURL, good+"x", `{}`), "The request cannot be decoded: it is not complete JSON."},
		{"too long", big, "The request cannot be decoded: it has more than 32 MB."},
		{"no reply", session(messagesURL, good, ""), "The reply cannot be decoded: it is empty."},
		{"binary", image, "The reply cannot be decoded: it is binary, image/png."},
		{"HTML", session(messagesURL, good, "<html>"), "The reply is not complete JSON, so it cannot be decoded."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			check(t, "notes", read(t, tt.s).Notes, []string{tt.want})
		})
	}
}

// ReadUsage must say the same as Read, only without the conversation.
func TestReadUsage(t *testing.T) {
	for _, s := range []store.Session{
		session(messagesURL, anthropicRequest, anthropicEvents),
		session(chatURL, chatRequest, chatChunks),
		session(responsesURL, responsesRequest, responsesStart+strings.ReplaceAll(responsesEnd, "OUTPUT", "[]")),
		session(messagesURL, anthropicRequest, `{"error":"no"}`),
	} {
		all := read(t, s)
		short, ok := ReadUsage(s, NewPrices())
		if !ok || short.Model != all.Model || short.Cost != all.Cost || !reflect.DeepEqual(short.Usage, all.Usage) {
			t.Errorf("%s: %+v\nwant %+v", s.URL, short, all)
		}
	}
}

func TestModelIn(t *testing.T) {
	for text, want := range map[string]string{
		`{"model":"a"}`:                             "a",
		`{"x":{"model":"b"}, "model" : "a"}`:        "a",
		`{"x":"\"model\":\"b\"","model":"a\"b"}`:    `a"b`,
		`{"name":"model","y":["model"],"model":""}`: "",
		`{"model":{"type":"string"}}`:               "",
		`{"model":`:                                 "",
		`{"model":"a`:                               "",
		`"model"`:                                   "",
	} {
		if got := modelIn(text); got != want {
			t.Errorf("modelIn(%s) = %q, want %q", text, got, want)
		}
	}
}

// IDs often have more digits than a float64 can keep.
func TestLongNumbersStay(t *testing.T) {
	request := `{"model":"m","messages":[{"role":"assistant","content":[{"type":"tool_use","name":"send","input":{"channel_id":1234567890123456789,"x":1.50}}]}]}`
	c := read(t, session(messagesURL, request, `{"usage":{"input_tokens":12,"output_tokens":3e2}}`))
	check(t, "arguments", c.Messages[0].Parts[0].Text, `{"channel_id":1234567890123456789,"x":1.50}`)
	check(t, "input", c.Usage.Input, int64(12))
	check(t, "output", c.Usage.Output, int64(300))

	for text, want := range map[string]bool{`{"a":1} `: true, `{"a":1}{}`: false, `{"a":1}]`: false, `{"a":1} x`: false, `null`: false, `[1]`: false} {
		if _, got := parseObject(text); got != want {
			t.Errorf("parseObject(%s) = %v, want %v", text, got, want)
		}
	}
}

package modelapi

import (
	"testing"
	"unicode/utf8"
)

// Nothing that a program or a server sends may stop trafficmcp. Run it longer with
//
//	go test -fuzz FuzzRead -fuzztime 1m ./internal/modelapi
func FuzzRead(f *testing.F) {
	urls := []string{messagesURL, chatURL, responsesURL}
	f.Add(0, anthropicRequest, anthropicEvents)
	f.Add(1, chatRequest, chatChunks)
	f.Add(2, responsesRequest, responsesStart+responsesEnd)
	f.Add(0, `{"model":1,"messages":[{"content":[[],{"type":"tool_result","content":{}}]}]}`, `{"content":{},"usage":{"input_tokens":-1e300}}`)
	f.Add(1, `{"messages":[null,{"tool_calls":[{}]}]}`, `{"choices":[{"message":null}],"usage":{"prompt_tokens":1e300}}`)
	f.Add(2, `{"model":[],"input":[{"type":"_call"},{"type":"_output"}]}`, "data: {\"type\":\"response.output_item.done\",\"output_index\":-5}\n\n")
	prices := NewPrices()
	f.Fuzz(func(t *testing.T, kind int, request, reply string) {
		s := session(urls[uint(kind)%3], request, reply)
		c, ok := Read(s, prices)
		short, okToo := ReadUsage(s, prices)
		if ok != okToo {
			t.Fatalf("Read says %v, and ReadUsage %v", ok, okToo)
		}
		if u := c.Usage; u != nil && (u.Input < 0 || u.Output < 0 || u.CacheRead < 0 || u.CacheWrite < 0) {
			t.Fatalf("usage = %+v", *u)
		}
		if c.Cost.USD < 0 || short.Cost.USD < 0 {
			t.Fatalf("cost = %+v", c.Cost)
		}
		if utf8.ValidString(reply) {
			for _, part := range c.Reply {
				if !utf8.ValidString(part.Text) {
					t.Fatalf("%q is not valid UTF-8", part.Text)
				}
			}
		}
	})
}

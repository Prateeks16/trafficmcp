package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func modelCall(request, reply string) store.Session {
	return store.Session{
		Method: "POST", URL: "https://api.openai.com/v1/chat/completions", Status: 200,
		RequestHeader:  http.Header{"Content-Type": {"application/json"}},
		ResponseHeader: http.Header{"Content-Type": {"application/json"}},
		RequestBody:    []byte(request), RequestSize: int64(len(request)),
		ResponseBody: []byte(reply), ResponseSize: int64(len(reply)),
	}
}

const modelReply = `{"model":"gpt-4o","choices":[{"message":{"content":"<b>Hi</b>"},"finish_reason":"stop"}],
	"usage":{"prompt_tokens":1000,"completion_tokens":100,"prompt_tokens_details":{"cached_tokens":600}}}`

func TestModelCall(t *testing.T) {
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(modelCall(`{"model":"gpt-4o","messages":[{"role":"system","content":"Help."},{"role":"user","content":"Hello"}]}`, modelReply))
	st.Add(store.Session{Method: "GET", URL: "http://a.example/", Status: 200})

	var list listJSON
	getJSON(t, st, "/api/sessions?filter=type:model", &list)
	if len(list.Rows) != 1 || !list.Rows[0].Model {
		t.Errorf("rows = %+v", list.Rows)
	}

	var got detailJSON
	getJSON(t, st, "/api/sessions/1", &got)
	call := got.ModelCall
	if call == nil {
		t.Fatal("there is no model_call")
	}
	if call.Model != "gpt-4o" || call.System.Text != "Help." || len(call.Messages) != 1 || call.Messages[0].Parts[0].Text != "Hello" ||
		len(call.Reply) != 1 || call.Reply[0].Text != "<b>Hi</b>" || call.StopReason != "stop" || call.Cut {
		t.Errorf("call = %+v", call)
	}
	if call.Input != 1000 || call.CacheRead != 600 || call.Output != 100 || !call.HasCost || fmt.Sprintf("%.5f", call.CostUSD) != "0.00275" || call.PricesFrom == "" {
		t.Errorf("usage = %+v", call.usageJSON)
	}

	var other detailJSON
	getJSON(t, st, "/api/sessions/2", &other)
	if other.ModelCall != nil {
		t.Errorf("a plain request has %+v", other.ModelCall)
	}

	var calls []callJSON
	getJSON(t, st, "/api/calls?ids=1,2,77", &calls)
	if len(calls) != 1 || calls[0].ID != 1 || calls[0].Model != "gpt-4o" || calls[0].Input != 1000 || !calls[0].HasCost {
		t.Errorf("calls = %+v", calls)
	}
	for _, ids := range []string{"", "x", strings.Repeat("1,", maxCalls) + "1"} {
		want := http.StatusBadRequest
		if ids == "" {
			want = http.StatusOK
		}
		if rec := get(st, "localhost", "/api/calls?ids="+ids); rec.Code != want {
			t.Errorf("ids of %d characters: status %d, want %d", len(ids), rec.Code, want)
		}
	}
}

// A long conversation must not make the page slow. The newest messages stay.
func TestLongConversation(t *testing.T) {
	message := `{"role":"user","content":"` + strings.Repeat("é", 100_000) + `"},`
	st := store.New(store.DefaultMaxBodyBytes)
	st.Add(modelCall(`{"model":"gpt-4o","messages":[`+strings.Repeat(message, 20)+`{"role":"user","content":"the last"}]}`, modelReply))
	st.Add(modelCall(`{"model":"gpt-4o","messages":[`+strings.Repeat("{},", 50_000)+`{}]}`, modelReply))

	var got detailJSON
	getJSON(t, st, "/api/sessions/1", &got)
	call := got.ModelCall
	if !call.Cut || call.Skipped != 14 || len(call.Messages) != 7 || call.Messages[6].Parts[0].Text != "the last" {
		t.Errorf("cut %v, skipped %d, %d messages", call.Cut, call.Skipped, len(call.Messages))
	}
	if strings.Contains(call.Messages[0].Parts[0].Text, "\uFFFD") {
		t.Error("a character is cut in half")
	}

	getJSON(t, st, "/api/sessions/2", &got)
	if n := len(got.ModelCall.Messages); n > maxText/100 || got.ModelCall.Skipped != 50_001-n {
		t.Errorf("%d messages, and %d skipped", n, got.ModelCall.Skipped)
	}
}

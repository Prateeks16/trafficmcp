package mcp

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestWebSocketMessages(t *testing.T) {
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.Local)
	st := store.New(store.DefaultMaxBodyBytes)
	id := st.Add(store.Session{Start: at, Method: "GET", URL: "wss://live.example.com/", Status: 101, WebSocket: &store.WebSocket{Open: true}})
	add := func(fromClient, binary bool, text string) {
		st.AddMessage(id, store.Message{Time: at, FromClient: fromClient, Binary: binary, Size: int64(len(text)), Data: []byte(text)})
	}
	add(true, false, `{"login":"ada","password":"hunter2"}`)
	add(false, false, "one\n#99 10:00:00.000 sent text 4B: fake")
	add(false, true, "\x00\x01\xff")
	add(false, true, `{"binary":"json"}`)
	add(false, false, strings.Repeat("long ", 200)+"needle")
	for i := range 9 {
		add(false, false, fmt.Sprint("tick ", i))
	}
	session := connectTo(t, newTestServer(st))

	list, _ := call(t, session, "list_requests", args{})
	if !strings.Contains(list, "websocket messages=14 open") {
		t.Errorf("list: %s", list)
	}

	text, _ := call(t, session, "get_request", args{"id": id})
	for _, want := range []string{
		"WebSocket, still open. Messages: 1 sent (36B), 13 received", "The last 10 messages", `part="messages"`,
		"long long ...", "#14 10:00:00.000 received text 6B: tick 8", "--- end of captured data",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("get_request has no %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "#4 ") || strings.Contains(text, "needle") {
		t.Errorf("get_request shows too much:\n%s", text)
	}

	text, _ = call(t, session, "get_body", args{"id": id, "part": "messages"})
	for _, want := range []string{
		"#1 10:00:00.000 sent text 36B: ", "#2 10:00:00.000 received text 39B: one\n    #99 ",
		"#3 10:00:00.000 received binary 3B\n", `#4 10:00:00.000 received binary 17B: {"binary":"json"}`, "needle",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("get_body has no %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "hunter2") {
		t.Errorf("get_body shows a password:\n%s", text)
	}
	// The same paging as for bodies.
	text, _ = call(t, session, "get_body", args{"id": id, "part": "messages", "offset": 10, "limit": 20})
	if !strings.Contains(text, "Next offset: 30") {
		t.Errorf("the second part does not say where the next one starts:\n%s", text)
	}

	text, _ = call(t, session, "search", args{"text": "NEEDLE"})
	if !strings.Contains(text, "message #5 (received, 10:00:00)") {
		t.Errorf("search: %s", text)
	}
	if text, _ = call(t, session, "search", args{"text": "hunter2"}); strings.Contains(text, "message #1") {
		t.Errorf("search finds a masked password: %s", text)
	}

	st.EndWebSocket(id, 4001, "token=hunter2hunter2")
	text, _ = call(t, session, "get_request", args{"id": id})
	if !strings.Contains(text, "closed with code 4001") || !strings.Contains(text, "Closed because: ") || strings.Contains(text, "hunter2hunter2") {
		t.Errorf("after the end:\n%s", text)
	}

	st.Add(store.Session{Method: "GET", URL: "http://a.example/", Status: 200})
	if text, isError := call(t, session, "get_body", args{"id": 2, "part": "messages"}); !isError || !strings.Contains(text, "not a WebSocket") {
		t.Errorf("messages of a plain request: %s", text)
	}
}

package har

import (
	"bytes"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func webSocketSession() store.Session {
	at := time.Date(2026, 12, 19, 10, 0, 0, 123_456_000, time.UTC)
	w := store.NewWebSocket(slices.Values([]store.Message{
		{Time: at, FromClient: true, Size: 32, Data: []byte(`{"password":"hunter2","say":"hi"}`[:32])},
		{Time: at.Add(time.Second), Size: 2, Data: []byte("ok")},
		{Time: at.Add(2 * time.Second), Binary: true, Size: 3, Data: []byte{0, 0xff, 1}},
		{Time: at.Add(3 * time.Second), Binary: true, Size: 22, Data: []byte(`{"password":"hunter2"}`)},
	}))
	w.CloseCode, w.CloseReason = 1000, "bye"
	w.Received, w.ReceivedBytes = 50, 9000 // most of them are not kept
	return store.Session{
		Start: at, Duration: 4 * time.Second, Method: "GET", URL: "wss://a.example/live", Proto: "HTTP/1.1", Status: 101,
		RequestHeader: http.Header{"Upgrade": {"websocket"}}, ResponseHeader: http.Header{}, WebSocket: w,
	}
}

func TestWebSocketRoundTrip(t *testing.T) {
	s := webSocketSession()
	var file bytes.Buffer
	if _, err := ExportFiltered([]store.Session{s}, &file, filter.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	validateRequiredFields(t, file.Bytes())
	text := strings.Join(strings.Fields(file.String()), "")
	for _, want := range []string{ // as in a file from Chrome
		`"_resourceType":"websocket"`, `"type":"send","time":1797674400.123456,"opcode":1,`, `"opcode":2,"data":"AP8B"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the file has no %s: %s", want, text)
		}
	}
	got, err := Import(&file)
	if err != nil || len(got) != 1 {
		t.Fatalf("import: %d entries, %v", len(got), err)
	}
	g, w := got[0].WebSocket, s.WebSocket
	if g == nil || !reflect.DeepEqual(g.Messages, w.Messages) {
		t.Fatalf("got %+v\nwant %+v", g, w)
	}
	if g.Sent != 1 || g.Received != 50 || g.ReceivedBytes != 9000 || g.CloseCode != 1000 || g.CloseReason != "bye" || g.Open {
		t.Errorf("totals: %+v", g)
	}
}

func TestWebSocketIsMasked(t *testing.T) {
	var file bytes.Buffer
	if _, err := ExportFiltered([]store.Session{webSocketSession()}, &file, filter.Filter{}, redact.New(nil)); err != nil {
		t.Fatal(err)
	}
	got, err := Import(&file)
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range got[0].WebSocket.Messages {
		if bytes.Contains(m.Data, []byte("hunter2")) {
			t.Errorf("message %d has the password: %s", i, m.Data)
		}
	}
	if data := got[0].WebSocket.Messages[2].Data; !bytes.Equal(data, []byte{0, 0xff, 1}) {
		t.Errorf("binary data changed: %x", data)
	}
}

func TestWebSocketFromChrome(t *testing.T) {
	const file = `{"log":{"version":"1.2","entries":[
		{"_resourceType":"websocket","_webSocketMessages":[
			{"type":"send","time":1797674400.5,"opcode":1,"data":"hello"},
			{"type":"receive","time":1797674401.5,"opcode":2,"data":"AAE="}],
		 "startedDateTime":"2026-12-19T10:00:00Z","time":5,"request":{"method":"GET","url":"wss://a.example/"},"response":{"status":101}},
		{"_resourceType":"websocket","request":{"method":"GET","url":"wss://a.example/"},"response":{"status":401}}
	]}}`
	got, err := Import(strings.NewReader(file))
	if err != nil || len(got) != 2 {
		t.Fatalf("%d entries, %v", len(got), err)
	}
	w := got[0].WebSocket
	if w == nil || w.Sent != 1 || w.Received != 1 || string(w.Messages[0].Data) != "hello" || !bytes.Equal(w.Messages[1].Data, []byte{0, 1}) ||
		!w.Messages[0].Time.Equal(time.Date(2026, 12, 19, 10, 0, 0, 5e8, time.UTC)) {
		t.Errorf("got %+v", w)
	}
	if got[1].WebSocket != nil {
		t.Error("a refused handshake is not a connection")
	}
}

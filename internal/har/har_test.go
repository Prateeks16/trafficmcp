package har

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

func TestRoundTrip(t *testing.T) {
	s := store.Session{
		Start: time.Now().UTC().Truncate(time.Millisecond), Duration: 35 * time.Millisecond,
		Receive: 3 * time.Millisecond, Connection: "17", ServerIP: "192.0.2.1",
		Method: "POST", URL: "https://example.test/path?q=1", Proto: "HTTP/2.0", Status: 201,
		RequestHeader:  http.Header{"Content-Type": {"application/json"}, "X-Check": {"two", "one"}},
		ResponseHeader: http.Header{"Content-Type": {"image/png"}},
		RequestBody:    []byte(`{"name":"Ada"}`), ResponseBody: []byte{0x89, 'P', 'N', 'G', 0, 0xff},
	}
	s.RequestSize, s.ResponseSize = int64(len(s.RequestBody)), int64(len(s.ResponseBody))
	var buffer bytes.Buffer
	count, err := ExportFiltered([]store.Session{s}, &buffer, filter.Filter{}, nil)
	if err != nil || count != 1 {
		t.Fatalf("export: %d entries, %v", count, err)
	}
	validateRequiredFields(t, buffer.Bytes())
	got, err := Import(&buffer)
	if err != nil || len(got) != 1 {
		t.Fatalf("import: %d entries, %v", len(got), err)
	}
	g := got[0]
	if g.Method != s.Method || g.URL != s.URL || g.Status != s.Status || g.Proto != s.Proto ||
		!g.Start.Equal(s.Start) || g.Duration != s.Duration || g.Receive != s.Receive ||
		g.Connection != s.Connection || g.ServerIP != s.ServerIP || !g.Imported ||
		!reflect.DeepEqual(g.RequestHeader, s.RequestHeader) || !reflect.DeepEqual(g.ResponseHeader, s.ResponseHeader) ||
		!bytes.Equal(g.RequestBody, s.RequestBody) || !bytes.Equal(g.ResponseBody, s.ResponseBody) {
		t.Fatalf("got %+v, want fields of %+v", g, s)
	}
}

// Required objects and arrays from HAR 1.2, including empty cookies, headers,
// query strings and cache. Timing totals exclude unavailable phases.
func validateRequiredFields(t *testing.T, data []byte) {
	t.Helper()
	var archive struct {
		Log map[string]any `json:"log"`
	}
	if err := json.Unmarshal(data, &archive); err != nil {
		t.Fatal(err)
	}
	fields(t, archive.Log, "version", "creator", "entries")
	if archive.Log["version"] != "1.2" {
		t.Fatalf("unexpected HAR version %v", archive.Log["version"])
	}
	fields(t, archive.Log["creator"].(map[string]any), "name", "version")
	for _, value := range archive.Log["entries"].([]any) {
		entry := value.(map[string]any)
		fields(t, entry, "startedDateTime", "time", "request", "response", "cache", "timings")
		if _, err := time.Parse(time.RFC3339Nano, entry["startedDateTime"].(string)); err != nil {
			t.Fatal(err)
		}
		request := entry["request"].(map[string]any)
		fields(t, request, "method", "url", "httpVersion", "cookies", "headers", "queryString", "headersSize", "bodySize")
		response := entry["response"].(map[string]any)
		fields(t, response, "status", "statusText", "httpVersion", "cookies", "headers", "content", "redirectURL", "headersSize", "bodySize")
		fields(t, response["content"].(map[string]any), "size", "mimeType")
		timing := entry["timings"].(map[string]any)
		fields(t, timing, "send", "wait", "receive")
		sum := 0.0
		for _, name := range []string{"blocked", "dns", "connect", "send", "wait", "receive"} {
			if value, exists := timing[name]; exists {
				sum += max(0, value.(float64))
			}
		}
		for _, name := range []string{"send", "wait", "receive"} {
			if timing[name].(float64) < 0 {
				t.Fatalf("required timing %s is negative", name)
			}
		}
		if math.Abs(sum-entry["time"].(float64)) > 0.001 {
			t.Fatalf("timing total = %f, want %v", sum, entry["time"])
		}
	}
}

func fields(t *testing.T, object map[string]any, names ...string) {
	t.Helper()
	for _, name := range names {
		if object[name] == nil {
			t.Fatalf("required field %q missing or null in %v", name, object)
		}
	}
}

func TestBrowserExports(t *testing.T) {
	for _, tt := range []struct{ name, data, body string }{
		{"Chrome", `{"log":{"version":"1.2","creator":{"name":"WebInspector","version":"537.36"},
		"pages":[],"entries":[{"startedDateTime":"2026-12-19T00:00:00.000Z","time":10,
		"_initiator":{"type":"script"},"_resourceType":"image","connection":"87",
		"request":{"url":"https://example.test/logo.png","method":"GET","httpVersion":"h2","headers":[],"cookies":[],"queryString":[],"headersSize":-1,"bodySize":0},
		"response":{"status":200,"statusText":"","httpVersion":"h2","headers":[],"cookies":[],"redirectURL":"",
		"_transferSize":123,"headersSize":-1,"bodySize":6,"content":{"size":6,"mimeType":"image/png","text":"iVBORwD/","encoding":"base64"}},
		"cache":{},"timings":{"send":0,"wait":8,"receive":2}}]}}`, "\x89PNG\x00\xff"},
		{"Firefox", `{"log":{"version":"1.2","creator":{"name":"Firefox","version":"145.0"},"browser":{"name":"Firefox","version":"145.0"},
		"entries":[{"pageref":"page_1","startedDateTime":"2026-12-19T00:00:00.000+00:00","time":7,
		"request":{"method":"GET","url":"http://example.test/","httpVersion":"HTTP/1.1","headers":[{"name":"Host","value":"example.test"}]},
		"response":{"status":200,"httpVersion":"HTTP/1.1","headers":[{"name":"Content-Encoding","value":"gzip"}],"content":{"mimeType":"text/plain","text":"hello"}},
		"timings":{"blocked":-1,"dns":0,"connect":0,"send":0,"wait":6,"receive":1}}]}}`, "hello"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Import(strings.NewReader(tt.data))
			if err != nil || len(got) != 1 {
				t.Fatalf("import: %v, %v", got, err)
			}
			if string(got[0].ResponseBody) != tt.body || got[0].Status != 200 || !got[0].Imported ||
				got[0].BodyHeaders(false).Get("Content-Encoding") != "" {
				t.Fatalf("bad imported entry: %+v", got[0])
			}
		})
	}
}

func TestMaskedFailure(t *testing.T) {
	s := store.Session{
		Start: time.Now(), Method: "POST", URL: "https://example.test/?token=query-secret", Status: 502,
		RequestHeader: http.Header{"Authorization": {"Bearer header-secret"}, "Content-Type": {"application/json"}},
		RequestBody:   []byte(`{"password":"body-secret"}`),
		Error:         "upstream ?token=error-secret",
	}
	var buffer bytes.Buffer
	if err := Export([]store.Session{s}, &buffer); err != nil {
		t.Fatal(err)
	}
	validateRequiredFields(t, buffer.Bytes())
	for _, secret := range []string{"query-secret", "header-secret", "body-secret", "error-secret"} {
		if strings.Contains(buffer.String(), secret) {
			t.Fatalf("export shows %q", secret)
		}
	}
	got, err := Import(&buffer)
	if err != nil || len(got) != 1 || got[0].Status != 0 || !strings.Contains(got[0].Error, "[masked") {
		t.Fatalf("failure did not round trip: %v, %v", got, err)
	}
}

package mcp

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Prateeks16/sentreq/internal/store"
)

// secretValues are all made up. Each one is planted in one place below, and
// must not appear in the answer of any tool.
var secretValues = map[string]string{
	"Authorization header":  "bearer-value-bearer",
	"Cookie header":         "cookie-value-cookie",
	"Set-Cookie header":     "setcookie-value-setcookie",
	"X-Api-Key header":      "apikey-value-apikey",
	"query parameter":       "query-value-query",
	"JSON password":         "jsonpassword-value-jsonpassword",
	"JSON refresh token":    "refresh-value-refresh",
	"form password":         "form-value-form",
	"token in HTML":         "ghp_Aa1Bb2Cc3Dd4Ee5Ff6Gg7Hh8Ii9Jj0Kk1Ll2",
	"late in a large body":  "late-value-late",
	"redirect in Location":  "location-value-location",
	"error text":            "error-value-error",
	"key of a JSON object":  "ghp_Zz1Bb2Cc3Dd4Ee5Ff6Gg7Hh8Ii9Jj0Kk1Ll2",
	"password in the URL":   "userinfo-value-userinfo",
	"proxy authentication":  "proxyauth-value-proxyauth",
	"compressed form value": "gzipform-value-gzipform",
}

// secretStore plants every secret in a session.
func secretStore(t *testing.T) *store.Store {
	secret := func(place string) string {
		value, ok := secretValues[place]
		if !ok {
			t.Fatalf("no secret for %q", place)
		}
		return value
	}
	st := store.New(store.DefaultMaxBodyBytes)
	addSession(st, store.Session{
		Method: "POST", URL: "https://api.example/login?access_token=" + secret("query parameter") + "&page=1", Status: 200,
		RequestHeader: http.Header{
			"Authorization":       {"Bearer " + secret("Authorization header")},
			"Cookie":              {"sid=" + secret("Cookie header") + "; theme=dark"},
			"X-Api-Key":           {secret("X-Api-Key header")},
			"Proxy-Authorization": {"Basic " + secret("proxy authentication")},
			"Content-Type":        {"application/json"},
		},
		RequestBody: []byte(`{"user":"ann","password":"` + secret("JSON password") + `"}`),
		ResponseHeader: http.Header{
			"Content-Type": {"application/json"},
			"Set-Cookie":   {"sid=" + secret("Set-Cookie header") + "; HttpOnly"},
			"Location":     {"https://app.example/?code=" + secret("redirect in Location")},
		},
		ResponseBody: []byte(`{"data":{"refresh_token":"` + secret("JSON refresh token") + `"},"owners":{"` + secret("key of a JSON object") + `":1}}`),
	})
	addSession(st, store.Session{
		Method: "POST", URL: "http://ann:" + secret("password in the URL") + "@shop.example/login", Status: 200,
		RequestHeader:  http.Header{"Content-Type": {"application/x-www-form-urlencoded"}},
		RequestBody:    []byte("user=ann&password=" + secret("form password")),
		ResponseHeader: http.Header{"Content-Type": {"text/html"}},
		ResponseBody:   []byte("<html>Your token: " + secret("token in HTML") + "</html>"),
	})
	// Large JSON, where tools show an outline, and cut the text at 4096 bytes.
	// The secret lies right across that cut.
	padding := strings.Repeat("x", 4096-len(`{"a":"","token":"`)-5)
	addSession(st, store.Session{
		Method: "GET", URL: "http://api.example/large", Status: 200,
		ResponseHeader: http.Header{"Content-Type": {"application/json"}},
		ResponseBody:   []byte(`{"a":"` + padding + `","token":"` + secret("late in a large body") + `"}`),
	})
	addSession(st, store.Session{
		Method: "POST", URL: "http://api.example/gzip", Error: `Post "http://b.example/?token=` + secret("error text") + `": EOF`,
		RequestHeader: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}, "Content-Encoding": {"gzip"}},
		RequestBody:   gzipped(t, "client_secret="+secret("compressed form value")),
	})
	return st
}

// This is the acceptance test of the masking: it calls every tool on sessions
// that are full of secrets.
func TestNoSecretInAnyAnswer(t *testing.T) {
	st := secretStore(t)
	session := connectTo(t, newTestServer(st))

	called := make(map[string]bool)
	masked := false
	check := func(tool string, arguments args) {
		t.Helper()
		called[tool] = true
		got, _ := call(t, session, tool, arguments)
		masked = masked || strings.Contains(got, "[masked, ")
		for place, secret := range secretValues {
			// Half a secret is bad enough, so look for the parts as well.
			half := len(secret) / 2
			if strings.Contains(got, secret[:half]) || strings.Contains(got, secret[half:half+8]) {
				t.Errorf("%s(%v) shows the secret %q:\n%s", tool, arguments, place, got)
			}
		}
	}

	check("list_requests", nil)
	check("changes_since", nil)
	path := filepath.Join(t.TempDir(), "masked.har")
	check("export_har", args{"path": path})
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for place, secret := range secretValues {
		if strings.Contains(string(data), secret) {
			t.Errorf("export_har left the secret in %s", place)
		}
	}
	// It knows no field, so the answers name all of them.
	anything := "{content: {'*/*': {schema: {additionalProperties: false}}}}"
	operation := "{parameters: [{name: a, in: path, schema: {enum: [x]}}], requestBody: " + anything + ", responses: {default: " + anything + "}}"
	description := filepath.Join(t.TempDir(), "api.yaml")
	os.WriteFile(description, fmt.Appendf(nil, "openapi: 3.0.0\npaths:\n  /{a}: &p {get: %s, post: %[1]s}\n  /{b}/{a}: *p\n  /{c}/{b}/{a}: *p\n", operation), 0o600)
	for id := uint64(1); id <= st.LastID(); id++ {
		check("get_request", args{"id": id})
		check("check_request", args{"id": id, "file": description})
		for _, language := range []string{"python", "javascript", "go"} {
			check("export_curl", args{"id": id, "language": language})
		}
		check("get_request", args{"id": id, "compare_with": id%st.LastID() + 1})
		check("export_curl", args{"id": id})
		check("wait_for_request", args{"since": id - 1})
		for _, part := range []string{partRequest, partResponse} {
			check("get_body", args{"id": id, "part": part, "limit": maxBodyLimit})
			check("get_body", args{"id": id, "part": part, "shape": true})
			// Small parts at every offset near the secret that crosses a cut.
			for offset := 4060; offset < 4130; offset += 7 {
				check("get_body", args{"id": id, "part": part, "offset": offset, "limit": 7})
			}
		}
	}
	// Words that stand next to the secrets, to get snippets of their places.
	for _, word := range []string{"bearer", "sid", "api", "access_token", "password", "refresh", "owners", "token", "code", "client", "ann", "masked"} {
		check("search", args{"text": word})
	}
	// Searching for a secret must not even confirm that it is there.
	for place, secret := range secretValues {
		for tool, arguments := range map[string]args{"search": {"text": secret}, "list_requests": {"filter": secret}} {
			if got, _ := call(t, session, tool, arguments); !strings.Contains(got, "None of the") {
				t.Errorf("%s finds the secret %q:\n%s", tool, place, got)
			}
		}
	}

	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if !called[tool.Name] {
			t.Errorf("this test never called %s", tool.Name)
		}
	}
	if !masked {
		t.Error("no answer contains a masked value, so this test proves nothing")
	}
}

func TestUnmaskShowsChosenHeader(t *testing.T) {
	session := connectTo(t, newTestServer(secretStore(t), "x-api-key"))
	got, _ := call(t, session, "get_request", args{"id": 1})
	if !strings.Contains(got, "X-Api-Key: "+secretValues["X-Api-Key header"]) {
		t.Errorf("the X-Api-Key header is still masked:\n%s", got)
	}
	if strings.Contains(got, secretValues["Authorization header"]) {
		t.Error("the Authorization header is shown too")
	}
}

func TestCurlListsMaskedPlaces(t *testing.T) {
	session := connectTo(t, newTestServer(secretStore(t)))
	got, _ := call(t, session, "export_curl", args{"id": 1})
	want := "which the user has to fill in: URL, Authorization header, Cookie header, Proxy-Authorization header, X-Api-Key header, request body."
	if !strings.Contains(got, want) {
		t.Errorf("%q is missing in:\n%s", want, got)
	}
}

package redact

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// These look like real tokens, but are made up.
const (
	githubToken = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
	jwt         = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl"
)

func TestHeader(t *testing.T) {
	tests := []struct{ name, value, want string }{
		{"Authorization", "Bearer abc123", "Bearer [masked, 6 chars]"},
		{"authorization", "Basic dTpw", "Basic [masked, 4 chars]"},
		{"Authorization", "my secret", "[masked, 9 chars]"}, // "my" is no known scheme
		{"Proxy-Authorization", "Basic dTpw", "Basic [masked, 4 chars]"},
		{"Cookie", "sid=abc; theme=dark", "sid=[masked, 3 chars]; theme=[masked, 4 chars]"},
		{"Cookie", "bare", "[masked, 4 chars]"},
		{"Set-Cookie", "sid=abc; Path=/; HttpOnly", "sid=[masked, 3 chars]; Path=/; HttpOnly"},
		{"X-Api-Key", "abc", "[masked, 3 chars]"},
		{"X-Goog-Api-Key", "abc", "[masked, 3 chars]"},
		{"X-Auth-Token", "abc", "[masked, 3 chars]"},
		{"X-CSRF-Token", "", ""},
		{"Content-Type", "application/json", "application/json"},
		{"Sec-WebSocket-Key", "abc", "abc"},
		{"Location", "/done?code=abc&state=1", "/done?code=[masked, 3 chars]&state=1"},
		{"X-Custom", "uses " + githubToken, "uses [masked, 40 chars]"},
		{"Code", "E42", "E42"}, // only a secret as a parameter, see TestCodeAndKey
		{"Key", "users/7", "users/7"},
	}
	r := New(nil)
	for _, tt := range tests {
		if got := r.Header(tt.name, tt.value); got != tt.want {
			t.Errorf("Header(%q, %q) = %q, want %q", tt.name, tt.value, got, tt.want)
		}
	}
}

func TestURL(t *testing.T) {
	tests := []struct{ url, want string }{
		{"https://a.example/users?page=2&q=a%20b", "https://a.example/users?page=2&q=a%20b"},
		{"https://a.example/?access_token=abc&page=2", "https://a.example/?access_token=[masked, 3 chars]&page=2"},
		{"https://a.example/?Api-Key=a'b\"c", "https://a.example/?Api-Key=[masked, 5 chars]"},
		{"https://a.example/?client%5Fsecret=abc", "https://a.example/?client%5Fsecret=[masked, 3 chars]"},
		{"https://a.example/#id_token=abc", "https://a.example/#id_token=[masked, 3 chars]"},
		{"https://ann:hunter2@a.example/", "https://ann:[masked, 7 chars]@a.example/"},
		{"https://a.example/?" + githubToken, "https://a.example/?[masked, 40 chars]"},
		{
			"https://a.example/?next=https%3A%2F%2Fb.example%2F%3Ftoken%3Dabc",
			"https://a.example/?next=https%3A%2F%2Fb.example%2F%3Ftoken%3D%5Bmasked%2C+3+chars%5D",
		},
		{"down.example:443", "down.example:443"},
	}
	r := New(nil)
	for _, tt := range tests {
		if got := r.URL(tt.url); got != tt.want {
			t.Errorf("URL(%q)\n got %q\nwant %q", tt.url, got, tt.want)
		}
	}
}

func TestBody(t *testing.T) {
	const form, anyType = "application/x-www-form-urlencoded", "text/plain"
	tests := []struct{ name, mediaType, text, want string }{
		{"form", form, "user=ann&password=a\"b c&x=1", "user=ann&password=[masked, 5 chars]&x=1"},
		{"form with JSON inside", form, "payload=%7B%22password%22%3A%22abc%22%7D",
			"payload=%7B%22password%22%3A%22%5Bmasked%2C+3+chars%5D%22%7D"},
		{"JSON sent as a form", form, `{"password":"a&b"}`, `{"password":"[masked, 3 chars]"}`},

		{"JSON at any depth", anyType, `{"a":[{"refreshToken" : "abc","n":1}]}`, `{"a":[{"refreshToken" : "[masked, 3 chars]","n":1}]}`},
		{"JSON number", anyType, `{"pwd":123456,"n":1}`, `{"pwd":"[masked, 6 chars]","n":1}`},
		{"JSON without a value", anyType, `{"token":null,"secret":"","cookies":[],"auth":false}`, `{"token":null,"secret":"","cookies":[],"auth":false}`},
		{"JSON object and array", anyType, `{"session":{"id":"a}b","x":[1]},"cookies":["a]"],"n":1}`,
			`{"session":"[masked, 20 chars]","cookies":"[masked, 6 chars]","n":1}`},
		{"JSON with escapes", anyType, `{"password":"a\"b\\","n":"password"}`, `{"password":"[masked, 6 chars]","n":"password"}`},
		{"JSON in a JSON string", anyType, `{"body":"{\"password\":\"a\\\"b\",\"n\":1}"}`, `{"body":"{\"password\":\"[masked, 6 chars]\",\"n\":1}"}`},
		{"JSON cut off in the secret", anyType, `{"password":"abc`, `{"password":"[masked, 3 chars]"`},
		{"counts of tokens are no secrets", anyType, `{"max_tokens":100,"token_type":"bearer"}`, `{"max_tokens":100,"token_type":"bearer"}`},
		{"after a lone quote", anyType, `5" tall, "password":"abc"`, `5" tall, "password":"[masked, 3 chars]"`},

		{"link in HTML", anyType, `<a href="/x?a=1&amp;token=abc">`, `<a href="/x?a=1&amp;token=[masked, 3 chars]">`},
		{"link in JSON", anyType, `{"next":"/x?a=1\u0026token=abc"}`, `{"next":"/x?a=1\u0026token=[masked, 3 chars]"}`},
		{"encoded link in HTML", anyType, `<a href="/x?next=%2Fy%3Ftoken%3Dabc">`, `<a href="/x?next=%2Fy%3Ftoken%3D%5Bmasked%2C+3+chars%5D">`},
		{"login page stays readable", anyType, "<input name=\"password\">\n\n<p>Hi</p>", "<input name=\"password\">\n\n<p>Hi</p>"},
		{"multipart", "multipart/form-data",
			"--b\r\nContent-Disposition: form-data; name=\"password\"\r\n\r\nabc\r\n--b\r\nContent-Disposition: form-data; name=\"n\"\r\n\r\n1\r\n--b--",
			"--b\r\nContent-Disposition: form-data; name=\"password\"\r\n\r\n[masked, 4 chars]\n--b\r\nContent-Disposition: form-data; name=\"n\"\r\n\r\n1\r\n--b--"},
	}
	r := New(nil)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := r.Body(tt.text, tt.mediaType); got != tt.want {
				t.Errorf("\n got %s\nwant %s", got, tt.want)
			}
		})
	}
}

// "code" and "key" are secrets in a URL or a form, but not in JSON.
func TestCodeAndKey(t *testing.T) {
	const form = "application/x-www-form-urlencoded"
	r := New(nil)
	tests := []struct{ name, got, want string }{
		{"URL", r.URL("https://a.example/?code=abc&key=defg"), "https://a.example/?code=[masked, 3 chars]&key=[masked, 4 chars]"},
		{"form", r.Body("code=abc&key=defg", form), "code=[masked, 3 chars]&key=[masked, 4 chars]"},
		{"multipart form", r.Text("Content-Disposition: form-data; name=\"code\"\r\n\r\nabc"),
			"Content-Disposition: form-data; name=\"code\"\r\n\r\n[masked, 3 chars]"},
		{"JSON error", r.Text(`{"error":{"code":"invalid_grant"},"key":"users/7"}`), `{"error":{"code":"invalid_grant"},"key":"users/7"}`},
		{"JSON in a form", r.Body("payload=%7B%22code%22%3A7%7D", form), "payload=%7B%22code%22%3A7%7D"},
		{"URL in JSON", r.Text(`{"code":7,"next":"/x?code=abc"}`), `{"code":7,"next":"/x?code=[masked, 3 chars]"}`},
		{"secret in JSON", r.Text(`{"key":"` + githubToken + `"}`), `{"key":"[masked, 40 chars]"}`},
		{"other names with key", r.Text(`{"api_key":"abc"}`), `{"api_key":"[masked, 3 chars]"}`},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s:\n got %s\nwant %s", tt.name, tt.got, tt.want)
		}
	}
}

func TestTokensInText(t *testing.T) {
	tests := []struct{ text, want string }{
		{"use Bearer abcdefgh1 now", "use Bearer [masked, 9 chars] now"},
		{"use basic dXNlcjpwYXNz now", "use basic [masked, 12 chars] now"},
		{"basic understanding, Basic Authentication", "basic understanding, Basic Authentication"},
		{"sk-proj-abcdefghij0123456789", "[masked, 28 chars]"},
		{`{"log":"a\nsk-abcdefghij0123456789"}`, `{"log":"a\n[masked, 23 chars]"}`},
		{"task-sk-loading", "task-sk-loading"},
		{"(" + githubToken + ")", "([masked, 40 chars])"},
		{"github_pat_11ABCDEFG0123456789_abc", "[masked, 34 chars]"},
		{"xoxb-123456789-abc", "[masked, 18 chars]"},
		{"AKIAIOSFODNN7EXAMPLE", "[masked, 20 chars]"},
		{"a " + jwt + " b", "a [masked, 49 chars] b"},
		{"postgres://ann:hunter2@db/x", "postgres://ann:[masked, 7 chars]@db/x"},
		{"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----\nrest", "[masked, 65 chars]\nrest"},
		{`Get "http://a.example/?token=abc": EOF`, `Get "http://a.example/?token=[masked, 3 chars]": EOF`},
		{"nothing secret here: 12:30, a@b.example", "nothing secret here: 12:30, a@b.example"},
	}
	r := New(nil)
	for _, tt := range tests {
		if got := r.Text(tt.text); got != tt.want {
			t.Errorf("Text(%q)\n got %q\nwant %q", tt.text, got, tt.want)
		}
	}
}

func TestUnmask(t *testing.T) {
	r := New([]string{"x-api-key", "Authorization", "page_token", "sid"})
	tests := []struct{ got, want string }{
		{r.Header("X-Api-Key", githubToken), githubToken},
		{r.Header("Authorization", "Bearer abcdefgh1"), "Bearer abcdefgh1"},
		{r.Header("X-Auth-Token", "abc"), "[masked, 3 chars]"},
		{r.Header("Cookie", "sid=abc; b=c"), "sid=abc; b=[masked, 1 chars]"},
		{r.URL("/?pageToken=abc&token=abc"), "/?pageToken=abc&token=[masked, 3 chars]"},
		{r.Text(`{"pageToken":"` + jwt + `","token":"abc"}`), `{"pageToken":"` + jwt + `","token":"[masked, 3 chars]"}`},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}

// Secrets in JSON must be found however deeply it is packed into strings.
func TestNestedJSONStaysValid(t *testing.T) {
	text := `{"password":"hunter2\\\"x","n":1}`
	for level := range 4 {
		masked := New(nil).Text(text)
		if strings.Contains(masked, "hunter2") {
			t.Errorf("level %d shows the secret: %s", level, masked)
		}
		if !json.Valid([]byte(masked)) {
			t.Errorf("level %d is no longer valid JSON: %s", level, masked)
		}
		packed, err := json.Marshal(map[string]string{"body": text})
		if err != nil {
			t.Fatal(err)
		}
		text = string(packed)
	}
}

// Texts that are made to be slow must not block a tool for minutes. Eight times
// the text should take about eight times as long. If the work for each field
// grew with the length of the text, it would be 64 times. A limit in seconds
// would not do, because the race detector makes this code 20 times slower.
func TestTimeGrowsWithSize(t *testing.T) {
	const small, large = 64 << 10, 512 << 10
	for name, piece := range map[string]string{
		"pairs":    "a=",
		"escapes":  "%25",
		"fields":   `"a":{`,
		"secrets":  `"token":[`,
		"quotes":   `\"`,
		"queries":  "&a=%26",
		"brackets": "[",
	} {
		// On a busy computer, any single measurement can be wrong: a short one is
		// sometimes far too low, and a pause can make a long one far too high.
		before := max(maskingTime(piece, small), maskingTime(piece, small), maskingTime(piece, small), time.Millisecond)
		after := min(maskingTime(piece, large), maskingTime(piece, large), maskingTime(piece, large))
		if after > 30*before {
			t.Errorf("%s: %v for 64 KB, but %v for 512 KB", name, before, after)
		}
	}
}

func maskingTime(piece string, size int) time.Duration {
	text := strings.Repeat(piece, size/len(piece))
	r := New(nil)
	start := time.Now()
	r.Text(text)
	r.Body("x="+text, "application/x-www-form-urlencoded")
	return time.Since(start)
}

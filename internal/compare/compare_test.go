package compare

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/secrets"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// answer makes a session with this response.
func answer(contentType, body string) store.Session {
	return store.Session{
		Method: "GET", URL: "http://a.test/", Status: 200, ResponseHeader: http.Header{"Content-Type": {contentType}},
		ResponseBody: []byte(body), ResponseSize: int64(len(body)),
	}
}

// masked returns the masks for two exchanges, like package mcp does it.
func masked(a, b store.Session) Masks {
	r := redact.New(nil)
	return Masks{
		A: secrets.Mask(a, r).WithOthers(secrets.Of(b, r)), B: secrets.Mask(b, r).WithOthers(secrets.Of(a, r)),
	}
}

// diff writes the differences between two response bodies in a short form.
func diff(contentType, a, b string) string {
	body := Sessions(answer(contentType, a), answer(contentType, b), Masks{}).Response.Body
	var out []string
	if body.Same {
		out = append(out, "same")
	}
	for _, row := range body.Rows {
		out = append(out, rowText(row))
	}
	for _, line := range body.Lines {
		out = append(out, fmt.Sprintf("%s%d,%d %s", line.Kind, line.A, line.B, line.Text))
	}
	return strings.Join(append(out, body.Notes...), "\n")
}

func rowText(row Row) string {
	switch row.Only {
	case "a":
		return row.Name + ": only " + row.A
	case "b":
		return row.Name + ": new " + row.B
	}
	return row.Name + ": " + row.A + " -> " + row.B
}

func TestJSON(t *testing.T) {
	const written = "They mean the same, and are only written in another way."
	tests := []struct{ name, a, b, want string }{
		{"equal", `{"a":1}`, `{"a":1}`, "same"},
		{"other order and spaces", `{"a":1,"b":[true,null]}`, "{\"b\": [true, null],\n \"a\": 1}", written},
		{"other order of many", `{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"g":7}`, `{"g":7,"f":6,"e":5,"d":4,"c":3,"b":2,"a":1}`, written},
		{"other escapes", `{"a":"A/"}`, `{"a":"\u0041\/"}`, written},
		{"values", `{"user":{"name":"ada","id":7},"ok":true}`, `{"ok":false,"user":{"id":7,"name":"bob"}}`, "user.name: \"ada\" -> \"bob\"\nok: true -> false"},
		{"kinds", `{"a":null,"b":[]}`, `{"a":{"x":1},"b":{}}`, "a: null -> {\"x\":1}\nb: [] -> {}"},
		{"large numbers", `[12345678901234567890]`, `[12345678901234567891]`, "[0]: 12345678901234567890 -> 12345678901234567891"},
		{"added and removed", `{"a":1,"old":2}`, `{"a":1,"new":"x","also":3}`, "old: only 2\nnew: new \"x\"\nalso: new 3"},
		{"one more in the middle", `[1,2,3,4]`, `[1,2,9,3,4]`, "[2]: new 9"},
		{"one more before another order", `[{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6}]`, `[0,{"f":6,"e":5,"d":4,"c":3,"b":2,"a":1}]`, "[0]: new 0"},
		{"one less", `{"l":[{"id":1},{"id":2},{"id":3}]}`, `{"l":[{"id":1},{"id":3}]}`, `l[1]: only {"id":2}`},
		{"strange names", `{"a b":{"":1}}`, `{"a b":{"":2}}`, `["a b"][""]: 1 -> 2`},
		{"the same name twice", `{"a":1,"a":2}`, `{"a":2}`, written},
		{"all of it", `1`, `"1"`, `the whole body: 1 -> "1"`},
	}
	for _, tt := range tests {
		if got := diff("application/json", tt.a, tt.b); got != tt.want {
			t.Errorf("%s: got\n%s\nwant\n%s", tt.name, got, tt.want)
		}
	}
}

func TestLines(t *testing.T) {
	text := func(lines ...string) string { return strings.Join(lines, "\n") }
	tests := []struct{ name, a, b, want string }{
		{"one line", text("1", "2", "3", "4", "5", "6", "7"), text("1", "2", "3", "x", "5", "6", "7"),
			text("=2,2 2", "=3,3 3", "a4,0 4", "b0,4 x", "=5,5 5", "=6,6 6")},
		{"two places", text("a", "1", "2", "3", "4", "5", "6", "b"), text("1", "2", "3", "4", "5", "6"),
			text("a1,0 a", "=2,1 1", "=3,2 2", "...0,0 ", "=6,5 5", "=7,6 6", "a8,0 b")},
		{"at the end", "a\n", "a", text("=1,1 a", "a2,0 ")},
		{"nothing in common", "a", "b", text("a1,0 a", "b0,1 b")},
	}
	for _, tt := range tests {
		if got := diff("text/plain", tt.a, tt.b); got != tt.want {
			t.Errorf("%s: got\n%s\nwant\n%s", tt.name, got, tt.want)
		}
	}
	long := strings.Repeat("x", 5000)
	if got := diff("text/plain", long+"old"+long, long+"new"+long); len(got) > 700 || !strings.Contains(got, "old") || !strings.Contains(got, "new") {
		t.Errorf("a long line became %q", got)
	}
}

func TestOtherBodies(t *testing.T) {
	got := diff("application/x-www-form-urlencoded", "a=1&b=2&b=3&c", "b=2&a=1&b=4&d=5")
	if want := "b: 2\n3 -> 2\n4\nc: only \nd: new 5"; got != want {
		t.Errorf("a form: got %q", got)
	}
	a, b := answer("image/png", "\x89PNG\x00\x01"), answer("image/png", "\x89PNG\x00\x02")
	body := Sessions(a, b, Masks{}).Response.Body
	if body.Same || !strings.HasPrefix(body.A, "6B, binary, image/png, SHA-256 ") || body.A == body.B {
		t.Errorf("binary: %+v", body)
	}
	if body := Sessions(a, b, masked(a, b)).Response.Body; body.Same || body.A != "6B, binary, image/png" || len(body.Notes) != 1 {
		t.Errorf("binary with secrets masked: %+v", body)
	}
	if body := Sessions(a, a, Masks{}).Response.Body; !body.Same {
		t.Errorf("the same binary: %+v", body)
	}
	if body := Sessions(a, answer("", ""), Masks{}).Response.Body; body.Same || body.B != "empty" {
		t.Errorf("against nothing: %+v", body)
	}
	// What is missing can differ.
	a = answer("text/plain", "start")
	a.ResponseSize = 1000
	if body := Sessions(a, a, Masks{}).Response.Body; body.Same || len(body.Notes) == 0 {
		t.Errorf("captured in part: %+v", body)
	}
}

func TestFactsAndHeaders(t *testing.T) {
	a := store.Session{
		Method: "GET", URL: "https://a.test/v1/x?page=1&q=a&t=5#top", Status: 200, Duration: 100 * time.Millisecond, Proto: "HTTP/2.0",
		RequestHeader: http.Header{"Accept": {"*/*"}, "X-Two": {"1", "2"}, "Cookie": {"sid=1; theme=dark"}},
	}
	b := store.Session{
		Method: "GET", URL: "https://a.test/v2/x?q=a&page=2", Error: "refused", Duration: 150 * time.Millisecond, Proto: "HTTP/2.0",
		RequestHeader: http.Header{"Accept": {"*/*"}, "X-Two": {"1", "3"}, "Cookie": {"theme=dark; sid=2"}, "Origin": {"x"}},
	}
	var got []string
	result := Sessions(a, b, Masks{})
	for _, row := range slices.Concat(result.Facts, result.Request.Headers) {
		if !row.Same {
			got = append(got, rowText(row))
		}
	}
	want := []string{
		"Path: /v1/x -> /v2/x", "?page: 1 -> 2", "?t: only 5", "Status: 200 OK -> no answer", "Error:  -> refused",
		"Cookie sid: 1 -> 2", "Origin: new x", "X-Two: 1\n2 -> 1\n3",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	b.Duration = time.Second
	for _, row := range Sessions(a, b, Masks{}).Facts {
		if row.Name == "Time" && row.Same {
			t.Error("ten times as long is no difference")
		}
	}
}

// The work and the answer have limits, and the answer must say when it reached one.
func TestLimitsAreSaid(t *testing.T) {
	list := func(value string) string { return "[" + strings.Repeat(value+",", 299) + value + "]" }
	numbered := func(prefix string, count int) string {
		var out strings.Builder
		for i := range count {
			fmt.Fprintf(&out, "%s%d\n", prefix, i)
		}
		return out.String()
	}
	long := strings.Repeat("some line\n", 450_000) // 4.5 MB
	object := func(value string) string {
		return `{"long":"` + strings.Repeat("x", maxCompared) + `","last":` + value + `}`
	}
	for _, tt := range []struct{ name, contentType, a, b, want string }{
		{"a difference after 4 MB", "text/plain", long + "a", long + "b", "Only the first 4 MB of each were compared.\nWhat was compared is the same."},
		{"JSON of more than 4 MB", "application/json", object("1"), object("2"), "Only the first 4 MB of each were compared."},
		{"many lines", "text/plain", numbered("a", 25_000), numbered("b", 25_000), "Only the first 20000 lines from the first difference on were compared."},
		{"many values", "application/json", list("1"), list("2"), "100 more differences are not listed."},
	} {
		if got := diff(tt.contentType, tt.a, tt.b); !strings.Contains(got, tt.want) {
			t.Errorf("%s: got %d bytes, %.300s", tt.name, len(got), got)
		}
	}
	a, b := answer("text/plain", "one\ntwo"), answer("text/plain", "one\nthree")
	b.ResponseSize = 1000
	if notes := Sessions(a, b, Masks{}).Response.Body.Notes; !slices.Contains(notes, "Not all of both was captured, so the rest can differ too.") {
		t.Errorf("captured in part: %q", notes)
	}
}

// A few bytes make a field, so a small text can have millions. The last ones count as one.
func TestNumberOfFieldsIsLimited(t *testing.T) {
	form := func(last string) string {
		var out strings.Builder
		for i := range maxFields + 1000 {
			fmt.Fprintf(&out, "f%d=1&", i)
		}
		return out.String() + "password=" + last
	}
	a, b := answer("application/x-www-form-urlencoded", form("hunter-one")), answer("application/x-www-form-urlencoded", form("hunter-two"))
	a.URL, b.URL = "http://a.test/?"+form("hunter-one"), "http://a.test/?"+form("hunter-two")
	a.RequestHeader = http.Header{"Cookie": {strings.Repeat(";", 3*maxFields) + "a=hunter-one"}}
	b.RequestHeader = http.Header{"Cookie": {strings.Repeat(";", 3*maxFields) + "a=hunter-two"}}
	if count := len(headerValues(a.RequestHeader, nil)); count != maxFields {
		t.Errorf("%d cookies", count)
	}
	for _, masks := range []Masks{{}, masked(a, b)} {
		result := Sessions(a, b, masks)
		if len(result.Facts) > maxFields+20 {
			t.Errorf("%d parameters", len(result.Facts))
		}
		if rows := result.Response.Body.Rows; len(rows) != 1 || rows[0].Name != " all other fields" {
			t.Errorf("got %+v", rows)
		}
		if got := fmt.Sprintf("%+v", result); strings.Contains(got, "hunter") != (masks == Masks{}) {
			t.Error("secrets are shown, or never")
		}
	}
}

// The reader learns that two secrets differ, and nothing about where.
func TestSecretsStayMasked(t *testing.T) {
	const one, two = "sk-hunter2hunter2-one-aaaa", "sk-hunter2hunter2-two-bbbb"
	make := func(secret, other string) store.Session {
		s := answer("application/json", `{"echo":"`+secret+`","password":"`+secret+`","nested":{"token":{"a":"`+secret+`"}},"other":"`+other+`"}`)
		s.URL = "http://a.test/?api_key=" + secret + "&x=1"
		s.RequestHeader = http.Header{"Authorization": {"Bearer " + secret}, "Cookie": {"sid=" + secret}, "Content-Type": {"text/plain"}}
		s.RequestBody = []byte("first\nmy password=" + secret + "\nlast " + other)
		s.RequestSize = int64(len(s.RequestBody))
		return s
	}
	// Each session also repeats a secret of the other one.
	a, b := make(one, two), make(two, one)
	both := masked(a, b)
	got := fmt.Sprintf("%+v", Sessions(a, b, both))
	if strings.Contains(got, "hunter2") || strings.Contains(got, "-one-") || strings.Contains(got, "-two-") {
		t.Errorf("it shows a secret: %s", got)
	}
	result := Sessions(a, b, both)
	differ := 0
	for _, row := range slices.Concat(result.Facts, result.Request.Headers, result.Response.Body.Rows) {
		if !row.Same && row.A == row.B && strings.Contains(row.A, "[masked, ") {
			differ++
		}
	}
	if differ != 7 { // ?api_key, Authorization, Cookie sid, and four in the JSON
		t.Errorf("%d masked values differ: %s", differ, got)
	}
	if plain := fmt.Sprintf("%+v", Sessions(a, b, Masks{})); !strings.Contains(plain, one) {
		t.Error("the user does not see the values either")
	}
}

// Whatever the two texts are, the steps have to lead from one to the other.
func TestAlignIsRight(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		a, b := make([]int, random.IntN(12)), make([]int, random.IntN(12))
		for i := range a {
			a[i] = random.IntN(4)
		}
		for i := range b {
			b[i] = random.IntN(4)
		}
		steps, ok := align(len(a), len(b), func(i, j int) bool { return a[i] == b[j] })
		i, j, changes := 0, 0, 0
		for _, step := range steps {
			switch step {
			case '=':
				if a[i] != b[j] {
					t.Fatalf("%v, %v: %s says that %d and %d are the same", a, b, steps, i, j)
				}
				i++
				j++
			case 'a':
				i++
				changes++
			case 'b':
				j++
				changes++
			}
		}
		if !ok || i != len(a) || j != len(b) || changes != leastChanges(a, b) {
			t.Fatalf("%v, %v: %s has %d changes and ends at %d, %d", a, b, steps, changes, i, j)
		}
	}
}

// leastChanges is the slow and simple way to find how many changes it takes.
func leastChanges(a, b []int) int {
	if len(a) == 0 || len(b) == 0 {
		return len(a) + len(b)
	}
	table := make([][]int, len(a)+1)
	for i := range table {
		table[i] = make([]int, len(b)+1)
		for j := range table[i] {
			switch {
			case i == 0 || j == 0:
				table[i][j] = i + j
			case a[i-1] == b[j-1]:
				table[i][j] = table[i-1][j-1]
			default:
				table[i][j] = 1 + min(table[i-1][j], table[i][j-1])
			}
		}
	}
	return table[len(a)][len(b)]
}

// Texts that are made to be slow. There are three tries, so that a pause of the
// computer does not matter.
func TestHugeBodiesAreFast(t *testing.T) {
	random := rand.New(rand.NewPCG(3, 4))
	noise := func(separator string) string {
		var out strings.Builder
		for out.Len() < 4_000_000 {
			fmt.Fprintf(&out, "%d%s", random.IntN(10), separator)
		}
		return out.String()
	}
	deep := func(last string) string { return strings.Repeat(`{"a":[`, 4900) + last + strings.Repeat("]}", 4900) }
	for name, bodies := range map[string][2]string{
		"short lines":     {noise("\n"), noise("\n")},
		"empty lines":     {strings.Repeat("\n", 4_000_000), "x" + strings.Repeat("\n", 3_999_000)},
		"one line":        {strings.Repeat("a", 4_000_000), strings.Repeat("a", 3_900_000)},
		"lists":           {"[" + noise(",") + "1]", "[" + noise(",") + "1]"},
		"deep":            {deep("1"), deep("2")},
		"many names":      {`{"a":` + strings.Repeat(`{"b":[],"c":`, 9000) + "1" + strings.Repeat("}", 9001), `{"a":` + strings.Repeat(`{"c":2,"b":`, 9000) + "1" + strings.Repeat("}", 9001)},
		"brackets":        {strings.Repeat("[", 4_000_000), strings.Repeat("[", 3_000_000)},
		"names in a form": {strings.Repeat("a=1&", 900_000), strings.Repeat("a=2&", 900_000)},
	} {
		kind := map[bool]string{true: "application/x-www-form-urlencoded", false: "text/plain"}[strings.Contains(name, "form")]
		a, b := answer(kind, bodies[0]), answer(kind, bodies[1])
		const limit = 6 * time.Second
		took := time.Hour
		var result Result
		for try := 0; try < 3 && took > limit; try++ {
			started := time.Now()
			result = Sessions(a, b, masked(a, b))
			took = time.Since(started)
		}
		if took > limit {
			t.Errorf("%s: it took %s", name, took)
		}
		size := 0
		for _, row := range result.Response.Body.Rows {
			size += len(row.Name) + len(row.A) + len(row.B)
		}
		for _, line := range result.Response.Body.Lines {
			size += len(line.Text) + 1
		}
		if result.Response.Body.Same || size == 0 || size > 300_000 {
			t.Errorf("%s: %d bytes of differences, %q", name, size, result.Response.Body.Notes)
		}
	}
}

func FuzzCompare(f *testing.F) {
	f.Add("application/json", `{"a":[1,{"b":"x"}],"password":"y"}`, `{"a":[1,2],"a":3}`)
	f.Add("text/plain", "a\nb\nc", "a\r\nc\n")
	f.Add("application/x-www-form-urlencoded", "a=1&token=x", "&&=")
	f.Fuzz(func(t *testing.T, contentType, a, b string) {
		one, two := answer(contentType, a), answer(contentType, b)
		one.URL, two.URL = a, b
		one.RequestHeader, two.RequestHeader = http.Header{"Cookie": {a}}, http.Header{"Cookie": {b}}
		for _, masks := range []Masks{{}, masked(one, two)} {
			result := Sessions(one, two, masks)
			if a == b && !result.Response.Body.Same {
				t.Error("the same bodies differ")
			}
			if a != b && result.Response.Body.Same && len(result.Response.Body.A) > 0 && contentType == "text/plain" && !strings.Contains(a+b, "\x00") && validBoth(a, b) {
				t.Errorf("%q and %q are said to be the same", a, b)
			}
		}
	})
}

func validBoth(a, b string) bool {
	return strings.ToValidUTF8(a, "") == a && strings.ToValidUTF8(b, "") == b
}

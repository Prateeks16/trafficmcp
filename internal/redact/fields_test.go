package redact

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fieldPattern says what findFields looks for. The groups are the backslashes and
// the name in JSON, the name in a query, and the name in a multipart form.
const fieldPattern = `(\\*)"([^"\\=]{1,100})\\*"\s*:\s*` +
	`|(?:START[?&#]|&amp;|\\u0026)([^=&?#\s"<>\\]{1,100})=` +
	`|(?i:content-disposition:\s*form-data;[^\r\n]*\bname=)"([^"\r\n]{1,100})"[^\n]*\n(?:[^\r\n][^\n]*\n|\r[^\n]+\n)*\r?\n`

var (
	anywhere = regexp.MustCompile(strings.Replace(fieldPattern, "START", "", 1))
	// at the start of the text, a name needs no sign in front of it
	atStart = regexp.MustCompile(strings.Replace(fieldPattern, "START", "^|", 1))
)

func matchFields(text string) []field {
	var fields []field
	pattern := atStart
	for done := 0; ; {
		m := pattern.FindStringSubmatchIndex(text[done:])
		if m == nil {
			return fields
		}
		f := field{start: done + m[1]}
		pattern = anywhere
		name := func(group int) string { return text[done+m[group] : done+m[group+1]] }
		switch {
		case m[4] >= 0:
			f.kind, f.name, f.quote = jsonField, name(4), name(2)+`"`
		case m[6] >= 0:
			f.kind, f.name = queryField, unescape(name(6))
			pattern = atStart
		default:
			f.kind, f.name = multipartField, name(8)
		}
		fields = append(fields, f)
		done = f.start
	}
}

// findFields must find exactly what the pattern finds, or a secret stays visible.
func TestScanFindsTheSameFields(t *testing.T) {
	pieces := []string{
		`"`, `\`, `\\`, `:`, ` `, "\n", "\f", `a`, `token`, `=`, `&`, `?`, `#`, `&amp;`, `\u0026`, `%20`, `<`, "é", "\xff",
		"content-disposition:", `Content-Disposition: form-data; name="a"`, " form-data;", ` name="b"`, "\r\n", "\r\n\r\n",
		`"a":`, `\"b\" : `, strings.Repeat("x", 99), strings.Repeat("é", 100),
	}
	random := rand.New(rand.NewPCG(1, 2))
	found := 0
	for range 200_000 {
		var text strings.Builder
		for range random.IntN(14) {
			text.WriteString(pieces[random.IntN(len(pieces))])
		}
		want, got := matchFields(text.String()), findFields(text.String())
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%q:\n%+v, want\n%+v", text.String(), got, want)
		}
		found += len(want)
	}
	if found < 10_000 {
		t.Errorf("only %d fields, so this proves little", found)
	}
}

// Masking runs over whole conversations with a model. This took 50 ms for 130 KB.
func TestLongTextIsFast(t *testing.T) {
	texts := map[string]string{
		"JSON":        `[` + strings.Repeat(`{"role":"user","content":"Read main.go and say what \"it\" does.\n"},`, 30_000) + `1]`,
		"backslashes": strings.Repeat(`\`, 2_000_000),
		"quotes":      strings.Repeat(`"`, 2_000_000),
		"spaces":      strings.Repeat(`"a" `, 500_000),
	}
	for name, text := range texts {
		start := time.Now()
		New(nil).Text(text)
		if took := time.Since(start); took > 3*time.Second {
			t.Errorf("%s: %d bytes took %v", name, len(text), took)
		}
	}
}

// A password can be the word "password". It must not hide the names of others.
func TestKnownNamesStay(t *testing.T) {
	r := New(nil).With(NewSecrets([]string{"password", "a-real-secret"}))
	if got := r.Text("the password is a-real-secret"); got != "the password is [masked, 13 chars]" {
		t.Errorf("got %q", got)
	}
}

// Any page can send texts like these, which look like one value inside of another.
// Without care, each of them is searched again and again.
func TestNestedTextsAreFast(t *testing.T) {
	texts := map[string]string{
		"queries":        strings.Repeat("?a=", 100_000) + "%20",
		"escapes":        strings.Repeat("?a=%20", 50_000),
		"broken escapes": strings.Repeat("?a=%20%", 50_000),
		"escaped names":  strings.Repeat("%3Fa%3D", 50_000) + "&a=%20",
		"JSON in values": strings.Repeat(`?a={"b":"%20`, 30_000),
		"values in JSON": `{"a":"` + strings.Repeat(`?token=x&b=%22`, 30_000),
		"form heads":     strings.Repeat(`content-disposition: form-data; name="a"`+"\r\nx", 40_000),
		"in one line":    strings.Repeat("content-disposition: form-data;", 10_000),
	}
	// And mixes that nobody thought of.
	pieces := []string{"?", "&", "=", "a", "?a=", "&token=", "%20", "%3D", "%253F", "%", "+", `"`, `\"`, `"a":`, `{"password":"`, "\n", ";", "//u:p@"}
	random := rand.New(rand.NewPCG(1, 2)) // the same ones each time
	for i := range 40 {
		var part, text strings.Builder
		for range 1 + random.IntN(6) {
			part.WriteString(pieces[random.IntN(len(pieces))])
		}
		for text.Len() < 200_000 {
			text.WriteString(part.String())
		}
		texts[fmt.Sprint("mix ", i, " ", part.String())] = text.String() + pieces[random.IntN(len(pieces))]
	}
	for name, text := range texts {
		start := time.Now()
		r := New(nil)
		r = r.With(NewSecrets(r.SecretsInBody(text, "application/x-www-form-urlencoded")))
		r.Text(text)
		if took := time.Since(start); took > 3*time.Second {
			t.Errorf("%s: %d bytes took %v", name, len(text), took)
		}
	}
}

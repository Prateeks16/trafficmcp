package redact

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEdit(t *testing.T) {
	const jsonType, formType = "application/json", "application/x-www-form-urlencoded"
	tests := []struct {
		name, text, mediaType string
		edits                 []Replacement
		want                  string
		missing               []string
		unsafe                bool
	}{
		{name: "next to a secret", text: `{"user":"ada","password":"hunter2","page":1}`, mediaType: jsonType,
			edits: []Replacement{{`"ada"`, `"bob"`}, {`"page":1`, `"page":2`}},
			want:  `{"user":"bob","password":"hunter2","page":2}`},
		{name: "a guess of a secret is not found", text: `{"password":"hunter2"}`, mediaType: jsonType,
			edits: []Replacement{{"h", "h"}, {"hunter2", "x"}}, want: `{"password":"hunter2"}`, missing: []string{"h", "hunter2"}},
		{name: "a letter in both", text: `{"note":"h","password":"hunter2"}`, mediaType: jsonType,
			edits: []Replacement{{"h", "i"}}, want: `{"note":"i","password":"hunter2"}`},
		{name: "the note itself", text: `{"password":"hunter2"}`, mediaType: jsonType,
			edits: []Replacement{{"[masked, 7 chars]", "x"}}, want: `{"password":"hunter2"}`, missing: []string{"[masked, 7 chars]"}},
		{name: "rename the field", text: `{"password":"hunter2"}`, mediaType: jsonType,
			edits: []Replacement{{"password", "note"}}, unsafe: true},
		{name: "break the quotes", text: `{"password":"hunter2"}`, mediaType: jsonType,
			edits: []Replacement{{`"password":"`, `"password":"","a":"`}}, unsafe: true},
		{name: "put a decoy in front", text: `{"password":"hunter2"}`, mediaType: jsonType,
			edits: []Replacement{{`{"password"`, `{"password":"hunter2","a"`}}, unsafe: true},
		{name: "rename a form field", text: "a=1&code=4711abc", mediaType: formType,
			edits: []Replacement{{"code", "note"}}, unsafe: true},
		{name: "a form", text: "a=1&code=4711abc", mediaType: formType,
			edits: []Replacement{{"a=1", "a=2"}}, want: "a=2&code=4711abc"},
		{name: "take the look of a token away", text: "call Bearer abcdefgh12345 now", mediaType: "text/plain",
			edits: []Replacement{{"Bearer", "bear"}}, unsafe: true},
		{name: "a secret in an encoded value", text: `u=https%3A%2F%2Fa.test%2F%3Ftoken%3Dabcdef&b=1`, mediaType: formType,
			edits: []Replacement{{"b=1", "b=2"}}, unsafe: true},
		{name: "a fake note in the text", text: `x [masked, 3 chars] y`, mediaType: "text/plain",
			edits: []Replacement{{"x", "z"}}, unsafe: true},
		{name: "publish a password", text: `{"password":"hunter2"}`, mediaType: jsonType,
			edits: []Replacement{{`{"password":"`, `{"public":true,"content":"Bearer `}}, unsafe: true},
		{name: "publish a field around it", text: `{"login":{"user":"ada","password":"hunter2"},"a":[1,2]}`, mediaType: jsonType,
			edits: []Replacement{{"login", "comment"}}, unsafe: true},
		{name: "put it into another field", text: `{"login":{"password":"hunter2"}}`, mediaType: jsonType,
			edits: []Replacement{{`{"login"`, `{"comment":{"login"`}, {"}}", "}}}"}}, unsafe: true},
		{name: "fields around it stay", text: `{"a":["\\\"{",{}],"login":{"b":"]","password":"hunter2","c":1},"d":[2]}`, mediaType: jsonType,
			edits: []Replacement{{`"]"`, `"[{"`}, {`"c":1`, `"c":{"e":3}`}, {`{}`, `{"f":4}`}, {"[2]", "[]"}},
			want:  `{"a":["\\\"{",{"f":4}],"login":{"b":"[{","password":"hunter2","c":{"e":3}},"d":[]}`},
		{name: "JSON that breaks", text: `{"password":"hunter2","a":1}`, mediaType: jsonType, edits: []Replacement{{"1}", "1"}}, unsafe: true},
		{name: "join two form fields", text: "token=one11&password=two22&x=1", mediaType: formType,
			edits: []Replacement{{"&password=", "%26password%3D"}}, unsafe: true},
		{name: "rename a form field after another", text: "password=one11&token=two22", mediaType: formType,
			edits: []Replacement{{"&token", "&new_token"}}, unsafe: true},
		{name: "add a login", text: `{"user":"ada"}`, mediaType: jsonType,
			edits: []Replacement{{`{"user"`, `{"api_key":"attacker","user"`}}, unsafe: true},
		{name: "add a login to a form", text: "user=ada&password=hunter2", mediaType: formType,
			edits: []Replacement{{"user=", "access_token=attacker&user="}}, unsafe: true},
		{name: "make a login of another field", text: `{"id":"ada-lovelace"}`, mediaType: jsonType,
			edits: []Replacement{{"id", "session"}}, unsafe: true},
		{name: "neither JSON nor a form", text: "name\r\nBearer abcdefgh12345\r\nx=1", mediaType: "multipart/form-data",
			edits: []Replacement{{"x=1", "x=2"}}, unsafe: true},
		{name: "text without secrets", text: "name\r\nx=1", mediaType: "text/plain", edits: []Replacement{{"x=1", "x=2"}}, want: "name\r\nx=2"},
		{name: "an empty old text", text: "abc", edits: []Replacement{{"", "x"}}, want: "abc", missing: []string{""}},
		{name: "not only ASCII", text: `{"password":"pässwörd","ü":"é"}`, mediaType: jsonType,
			edits: []Replacement{{"é", "è"}}, want: `{"password":"pässwörd","ü":"è"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, missing, err := New(nil).Edit(tt.text, tt.mediaType, tt.edits)
			if errors.Is(err, ErrUnsafeEdit) != tt.unsafe || got != tt.want || !reflect.DeepEqual(missing, tt.missing) {
				t.Errorf("got %q, missing %q, %v", got, missing, err)
			}
		})
	}
}

// The answer for a guess must be the same whether the guess is right or wrong.
func TestEditTellsNothingAboutSecrets(t *testing.T) {
	for _, guess := range []string{"h", "hunter2", `"hunter2"`, "r2", "zzz"} {
		text, missing, err := New(nil).Edit(`{"password":"hunter2","id":5}`, "application/json", []Replacement{{guess, "Q"}})
		if err != nil || len(missing) != 1 || text != `{"password":"hunter2","id":5}` {
			t.Errorf("guess %q: %q, %q, %v", guess, text, missing, err)
		}
	}
}

func TestWith(t *testing.T) {
	plain := New(nil)
	if plain.With(NewSecrets([]string{"abc", ""})) != plain {
		t.Error("short texts must not change the redactor")
	}
	r := plain.With(NewSecrets([]string{"s3cret/value", "abc"}))
	for _, text := range []string{
		"X-Api-Key was s3cret/value", "echo=s3cret%2Fvalue&abc=1",
	} {
		for form, got := range map[string]string{
			"text": r.Text(text), "body": r.Body(text, "application/x-www-form-urlencoded"),
			"header": r.Header("X-Echo", text), "url": r.URL("http://a.test/?" + text),
		} {
			if strings.Contains(got, "s3cret") {
				t.Errorf("%s: %q", form, got)
			}
		}
	}
}

func TestSecretsIn(t *testing.T) {
	r := New(nil)
	url := "https://a.test/?q=1&key=k3y&next=https%3A%2F%2Fb.test%2F%3Ftoken%3Dabcdef"
	if got := r.SecretsInURL(url); !reflect.DeepEqual(got, []string{"k3y", "abcdef"}) {
		t.Errorf("got %q", got)
	}
	if got := r.SecretsInHeaders(map[string][]string{"Cookie": {"a=1; b=two2"}}); !reflect.DeepEqual(got, []string{"1", "two2"}) {
		t.Errorf("got %q", got)
	}
}

func TestEditOfManySecretsIsFast(t *testing.T) {
	// Every secret is behind a long text, or deep inside of others.
	many := `{"a":"` + strings.Repeat("x", 500_000) + strings.Repeat(" Bearer abcdefgh1234", 8_000) + `","id":1}`
	deep := strings.Repeat(`{"password":"hunter2","a":[`, 1_000) + "1" + strings.Repeat("]}", 1_000)
	start := time.Now()
	for _, text := range []string{many, deep} {
		if _, _, err := New(nil).Edit(text, "application/json", []Replacement{{"1", "2"}}); err != nil {
			t.Error(err)
		}
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("this took %v", took)
	}
}

func TestHasSecret(t *testing.T) {
	for text, want := range map[string]bool{
		"access_token=attacker&user=": true, "user=a&code=1234": true, `"api_key":"attacker"`: true, "Bearer abcdefgh1234": true, "ghp_0123456789abcdefghij": true,
		"": false, "user=ada": false, `"plan":"pro"`: false, `{"max_tokens":5}`: false, "token": false,
	} {
		if got := HasSecret(text); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
}

// A server writes a secret in its own way, whatever way the client has used.
func TestKnownInEveryForm(t *testing.T) {
	for sent, forms := range map[string][]string{
		`s%3Aabcdef.sig%2Bnature`:                   {"s:abcdef.sig+nature", `s:abcdef.sig+nature`, "s%3Aabcdef.sig%2Bnature", "s%3aabcdef.sig%2bnature"},
		`qq%252Fqqqq`:                               {"qq/qqqq", "qq%2Fqqqq", `qq\/qqqq`},
		`pw\u0026secret\/x`:                         {"pw&secret/x", "pw&amp;secret/x", `pw\u0026secret/x`, "pw%26secret%2Fx"},
		`YWRhOmxvZ2luLXMzY3JldA==`:                  {"ada:login-s3cret", "login-s3cret", "YWRhOmxvZ2luLXMzY3JldA%3D%3D"},
		`"quoted value"`:                            {"quoted value", "quoted+value", "quoted%20value"},
		`{"a":["a-long-inner-one","x7k2m9"],"b":1}`: {"a-long-inner-one", "x7k2m9"},
		"from-a-form\r":                             {"from-a-form"},
	} {
		r := New(nil).With(NewSecrets([]string{sent}))
		for _, form := range append(forms, sent) {
			if got := r.Text("<" + form + ">"); !strings.HasPrefix(got, "<[masked, ") || !strings.HasSuffix(got, " chars]>") || strings.Count(got, "[") != 1 {
				t.Errorf("%s was sent, and %s became %s", sent, form, got)
			}
		}
	}
}

// A cookie with settings has words that are everywhere.
func TestKnownWordsStay(t *testing.T) {
	r := New(nil)
	header := map[string][]string{"Cookie": {
		`prefs=%7B%22country%22%3A%22Germany%22%2C%22theme%22%3A%22dark-mode%22%2C%22token%22%3A%22letters%22%2C%22id%22%3A%22a1b2c3%22%7D; ` +
			`lang=status; quoted="default"; session=letmein; sid=aBcDeFgH; long=abcdefghijklm; code=123456`,
	}}
	if got := r.Header("Cookie", header["Cookie"][0]); strings.Contains(got, "status") || strings.Count(got, "[masked") != 7 {
		t.Errorf("the header itself: %s", got)
	}
	with := r.With(NewSecrets(r.SecretsInHeaders(header)))
	const words = "Germany has the status default in dark-mode"
	if got := with.Text(words); got != words {
		t.Errorf("got %q", got)
	}
	for _, secret := range []string{"letters", "a1b2c3", "letmein", "aBcDeFgH", "abcdefghijklm", "123456"} {
		if got := with.Text("x " + secret); strings.Contains(got, secret) {
			t.Errorf("%q", got)
		}
	}
}

func TestKnownOverlap(t *testing.T) {
	r := New(nil).With(NewSecrets([]string{"abcdef123456", "abcdef123456.the-tail", "the-tail-is-long", "abcdxx"}))
	for text, want := range map[string]string{
		"x abcdef123456.the-tail y":         "x [masked, 21 chars] y",
		"x abcdef123456 y":                  "x [masked, 12 chars] y",
		"abcdef123456.the-tail-is-long.":    "[masked, 29 chars].",
		"abcdef12345 abcdef123456abcdxx":    "abcdef12345 [masked, 12 chars][masked, 6 chars]",
		"nothing here, not even abcdef1234": "nothing here, not even abcdef1234",
	} {
		if got := r.Text(text); got != want {
			t.Errorf("%q became %q, want %q", text, got, want)
		}
	}
}

func TestSecretsOfLogins(t *testing.T) {
	r := New(nil)
	if got := r.SecretsInHeaders(map[string][]string{"Authorization": {"MyScheme s3cret-word"}}); !slices.Contains(got, "s3cret-word") {
		t.Errorf("got %q", got)
	}
	if got := New([]string{"X-Api-Key"}).SecretsInHeaders(map[string][]string{"X-Api-Key": {"shown"}, "X-Key-Id": {"1"}}); len(got) != 0 {
		t.Errorf("the user wants to see %q", got)
	}
}

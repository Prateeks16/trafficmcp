package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// letters is a list of the characters of a text in JSON, such as ["a","b"].
func letters(text string) string {
	out, _ := json.Marshal(strings.Split(text, ""))
	return string(out)
}

// exchange is a request with one header, and a response with this body.
func exchange(header, value, contentType, body string) store.Session {
	s := store.Session{
		Method: "GET", URL: "http://a.test/", Status: 200, RequestHeader: http.Header{},
		ResponseHeader: http.Header{"Content-Type": {contentType}}, ResponseBody: []byte(body), ResponseSize: int64(len(body)),
	}
	if header != "" {
		s.RequestHeader.Set(header, value)
	}
	return s
}

const (
	formType = "application/x-www-form-urlencoded"
	jsonType = "application/json"
)

// holders have a secret, each at another place.
var holders = map[string]func(secret string) store.Session{
	"header": func(s string) store.Session { return exchange("X-Auth-Token", "Token "+s, "text/plain", "fine") },
	"cookie": func(s string) store.Session { return exchange("Cookie", "a=1; sid="+s+"; b=2", "text/plain", "fine") },
	"URL": func(s string) store.Session {
		out := exchange("", "", "text/plain", "fine")
		out.URL = "http://a.test/?x=1&api_key=" + s
		return out
	},
	"form": func(s string) store.Session { return exchange("", "", formType, "user=ada&password="+s+"&x=1") },
	"JSON": func(s string) store.Session { return exchange("", "", jsonType, `{"user":"ada","password":"`+s+`"}`) },
	"JSON list": func(s string) store.Session {
		return exchange("", "", jsonType, `{"user":"ada","password":`+letters(s)+`}`)
	},
	"JSON object": func(s string) store.Session {
		return exchange("", "", jsonType, `{"password":{"a":"`+s[:4]+`","b":"`+s[4:]+`"}}`)
	},
	"text": func(s string) store.Session {
		return exchange("", "", "text/plain", "first line\n/a?token="+s+"\nlast line")
	},
	"key": func(s string) store.Session {
		return exchange("", "", "text/plain", "a\n-----BEGIN PRIVATE KEY-----\n"+s[:4]+"\n"+s[4:]+"\n-----END PRIVATE KEY-----\nb")
	},
	"name and value of a header": func(s string) store.Session {
		out := exchange("X-Api-Key", "one&password="+s, formType, "x=one&password="+s)
		out.RequestSize = 0
		return out
	},
}

// guesses are what an agent can write itself to find out about a part of it.
var guesses = map[string]func(guess string) store.Session{
	"text": func(g string) store.Session { return exchange("", "", "text/plain", "x "+g+" y") },
	"cut text": func(g string) store.Session {
		out := exchange("", "", "text/plain", "x Token "+g)
		out.ResponseSize, out.Error = 9999, "client disconnected"
		return out
	},
	"cut text after an own secret": func(g string) store.Session {
		out := exchange("X-Api-Key", "0wn-s3cret", "text/plain", "x Token "+g)
		out.ResponseSize = 9999
		return out
	},
	"cut value": func(g string) store.Session {
		out := exchange("", "", "text/plain", "x sid="+g)
		out.ResponseSize = 9999
		return out
	},
	"line": func(g string) store.Session {
		return exchange("", "", "text/plain", "first line\n/a?token="+g+"\nlast line")
	},
	"form":       func(g string) store.Session { return exchange("", "", formType, "user=ada&password="+g+"&x=1") },
	"split form": func(g string) store.Session { return exchange("", "", formType, "x=one&password="+g+"&y=1") },
	"JSON":       func(g string) store.Session { return exchange("", "", jsonType, `{"user":"ada","password":"`+g+`"}`) },
	"JSON list": func(g string) store.Session {
		return exchange("", "", jsonType, `{"user":"ada","password":`+letters(g)+`}`)
	},
	"JSON object": func(g string) store.Session {
		return exchange("", "", jsonType, `{"password":{"a":"`+g+`","b":"zzz"}}`)
	},
	"JSON object, end": func(g string) store.Session {
		return exchange("", "", jsonType, `{"password":{"a":"zzz","b":"`+g+`"}}`)
	},
	"first line of a key": func(g string) store.Session {
		return exchange("", "", "text/plain", "a\n-----BEGIN PRIVATE KEY-----\n"+g+"\nzz\n-----END PRIVATE KEY-----\nb")
	},
	"last line of a key": func(g string) store.Session {
		return exchange("", "", "text/plain", "a\n-----BEGIN PRIVATE KEY-----\nzz\n"+g+"\n-----END PRIVATE KEY-----\nb")
	},
	"URL": func(g string) store.Session {
		out := exchange("", "", "text/plain", "fine")
		out.URL = "http://a.test/?x=1&api_key=" + g
		return out
	},
	"path": func(g string) store.Session {
		out := exchange("", "", "text/plain", "fine")
		out.URL = "http://a.test/" + g
		return out
	},
	"cookie":     func(g string) store.Session { return exchange("Cookie", "a=1; sid="+g+"; b=2", "text/plain", "fine") },
	"type":       func(g string) store.Session { return exchange("", "", "text/"+g, "fine") },
	"other name": func(g string) store.Session { return exchange("", "", jsonType, `{"`+g+`":1}`) },
}

func init() {
	// The secrets of the agent's own request are looked for in the other exchange. They
	// can begin before the secret there, or end after it.
	for _, around := range []string{
		"%s", "token=%s", "password=%s", "api_key=%s", "sid=%s", "Token %s", `"password":"%s`, `"password":["%s`,
		"KEY-----\n%s", "first line\n/a?token=%s", "?token=%s", "%s\nlast line", "%s&x=1", `%s"}`, "%s; b=2", "=%s", "one&password=%s",
	} {
		guesses["own secret "+around] = func(g string) store.Session {
			return exchange("X-Api-Key", fmt.Sprintf(around, g), "text/plain", "fine")
		}
		// This one also hides some text in front of it, and could merge with it.
		guesses["two own secrets "+around] = func(g string) store.Session {
			out := exchange("X-Api-Key", fmt.Sprintf(around, g), "text/plain", "fine")
			out.RequestHeader.Set("X-Auth-Token", "first line\n/a?to")
			return out
		}
	}
}

// another returns another character of the same kind, which is not in the secret.
func another(c byte) string {
	switch {
	case c >= 'a':
		return "j"
	case c >= 'A':
		return "J"
	}
	return "3"
}

// An agent may learn whether a whole secret is right, because that is what a comparison
// is for. But if a part of one ever got another answer than a wrong guess, it could find
// any secret letter by letter.
func TestPartOfSecretCannotBeGuessed(t *testing.T) {
	const secret = "Q7zK2mP9xL4w"
	type try struct{ right, wrong string }
	var tries []try
	for n := 3; n < len(secret); n++ {
		start, end := secret[:n], secret[len(secret)-n:]
		tries = append(tries, try{start, start[:n-1] + another(start[n-1])}, try{end, another(end[0]) + end[1:]})
	}
	for holder, hold := range holders {
		for name, guess := range guesses {
			ask := func(text string, holderFirst bool) string {
				st := store.New(store.DefaultMaxBodyBytes)
				st.Add(hold(secret))
				st.Add(guess(text))
				tools := &tools{source: st, redactor: redact.New(nil)}
				first, second := uint64(2), uint64(1)
				if holderFirst {
					first, second = second, first
				}
				answer, err := tools.compare(first, second)
				if err != nil {
					t.Fatal(err)
				}
				return strings.NewReplacer(text, "GUESS", strings.ToLower(text), "GUESS").Replace(answer)
			}
			for _, holderFirst := range []bool{true, false} {
				for _, g := range tries {
					if right, wrong := ask(g.right, holderFirst), ask(g.wrong, holderFirst); right != wrong {
						t.Errorf("%s, guessed with %q: %q can be told from %q:\n%s\n%s", holder, name, g.right, g.wrong, right, wrong)
						break
					}
				}
			}
		}
	}
}

// The other direction: the test above would also pass if nothing was compared at all.
func TestWholeSecretsAreCompared(t *testing.T) {
	const secret = "Q7zK2mP9xL4w"
	for name, hold := range holders {
		for other, same := range map[string]bool{secret: true, "Q7zK2mP9xL4J": false} {
			st := store.New(store.DefaultMaxBodyBytes)
			st.Add(hold(secret))
			st.Add(hold(other))
			answer, err := (&tools{source: st, redactor: redact.New(nil)}).compare(1, 2)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(answer, "No differences.") != same || strings.Contains(answer, secret[4:]) || strings.Contains(answer, other[4:]) {
				t.Errorf("%s, same secret %v: %s", name, same, answer)
			}
		}
	}
}

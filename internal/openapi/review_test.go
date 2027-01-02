package openapi

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// posted describes an API with one schema, and sends a body to it.
func posted(t *testing.T, version, schema, rest, text string) []string {
	t.Helper()
	spec := mustParse(t, "openapi: "+version+"\npaths: {/a: {post: {requestBody: {content: {'*/*': {schema: "+schema+"}}}}}}\n"+rest)
	kind := "application/json"
	if text != "" && !strings.ContainsAny(text[:1], "{[\"0123456789tfn\xef") {
		kind = "application/x-www-form-urlencoded"
	}
	return check(spec, Exchange{Method: "POST", URL: "http://localhost/a", RequestHeader: with("Content-Type", kind), RequestBody: sent(text)}, Hosts{})
}

const pets = `
components:
  schemas:
    Pet: {type: object, required: [petType], properties: {petType: {type: string}}, discriminator: &d {propertyName: petType, mapping: {cat: '#/components/schemas/Cat', dog: Dog}}}
    Cat: {allOf: [{$ref: '#/components/schemas/Pet'}, {type: object, properties: {lives: {type: integer}}}]}
    Dog: {allOf: [{$ref: '#/components/schemas/Pet'}, {type: object, properties: {bark: {type: boolean}}}]}
    Either: {oneOf: [{$ref: '#/components/schemas/Cat'}, {$ref: '#/components/schemas/Dog'}], discriminator: *d}
    Parent: {type: object, required: [kind], properties: {kind: {type: string}}, oneOf: [{$ref: '#/components/schemas/One'}, {$ref: '#/components/schemas/Two'}]}
    One: {allOf: [{$ref: '#/components/schemas/Parent'}, {type: object, properties: {n: {type: integer}}}]}
    Two: {allOf: [{$ref: '#/components/schemas/Parent'}, {type: object, properties: {m: {type: integer}}}]}
    Base: {type: object, properties: {id: {type: integer, readOnly: true}, name: {type: string}}}
    Filter: {type: object, oneOf: [{properties: {and: {type: array, items: {$ref: '#/components/schemas/Filter'}}}}, {properties: {and: {type: array, items: {$ref: '#/components/schemas/Filter'}}, or: {type: integer}}}]}
`

func TestSchemasAsPeopleWriteThem(t *testing.T) {
	ref := func(name string) string { return "{$ref: '#/components/schemas/" + name + "'}" }
	tests := []struct {
		version, schema, body string
		want                  []string
	}{
		{"3.0.0", ref("Either"), `{"petType":"cat","lives":9}`, nil},
		{"3.0.0", ref("Either"), `{"petType":"dog","lives":"9"}`, nil},
		{"3.0.0", ref("Either"), `{"petType":"cat","lives":"9"}`, []string{"request body lives: must be a whole number, but is text"}},
		{"3.0.0", ref("Either"), `{"petType":"cow"}`, []string{`request body petType: must be one of "cat", "dog"`}},
		{"3.0.0", ref("Either"), `{}`, []string{"request body petType: is missing"}},
		{"3.0.0", ref("Parent"), `{"kind":"one","n":1}`, nil},
		{"3.0.0", ref("Parent"), `{"n":1}`, []string{"request body kind: is missing"}},
		{"3.0.0", ref("One"), `{"kind":"one","n":1}`, nil},
		{"3.0.0", "{allOf: [" + ref("Base") + ", {required: [id, name]}]}", `{"name":"x"}`, nil},
		{"3.0.0", "{allOf: [" + ref("Base") + ", {required: [id, name]}]}", `{}`, []string{"request body name: is missing"}},
		{"3.1.0", "{properties: {n: {anyOf: [{type: integer, maximum: 5}, {type: 'null'}]}}}", `{"n":null}`, nil},
		{"3.1.0", "{properties: {n: {anyOf: [{type: integer, maximum: 5}, {type: 'null'}]}}}", `{"n":9}`, []string{"request body n: must be at most 5"}},
		{"3.1.0", "{properties: {n: {anyOf: [{type: integer}, {type: 'null'}]}}}", `{"n":"9"}`, []string{"request body n: must be a whole number or null, but is text"}},

		// What Go cannot read must not decide anything.
		{"3.0.0", "{patternProperties: {'^(?!n$).*$': {type: string}}}", `{"n":1}`, nil},
		{"3.0.0", "{additionalProperties: false, patternProperties: {'^(?!n$).*$': {type: string}}}", `{"m":"1"}`, nil},
		{"3.0.0", "{not: {pattern: '^(?=b)b'}}", `"a"`, nil},
		{"3.0.0", "{oneOf: [{pattern: '^(?=b)b'}, {pattern: '^(?=a)a'}]}", `"a"`, nil},

		{"3.0.0", "{properties: {at: {format: date-time}, on: {format: date-time}}}", `{"at":"2024-01-01T10:00:00","on":"2024-01-01T10:00:00.5+0000"}`, nil},
		{"3.0.0", "{properties: {at: {format: date-time}}}", `{"at":"2024-13-01T10:00:00Z"}`, []string{"request body at: must be a time such as 2027-01-31T10:00:00Z"}},
		{"3.0.0", "{type: object}", "\xef\xbb\xbf{}", nil},
		{"3.0.0", "{type: integer}", "1.0", nil},
		{"3.0.0", "{enum: [1]}", "1.0", nil},
		{"3.0.0", "{type: array, uniqueItems: true}", `[1,{"a":1,"b":2},{"b":2,"a":1.0}]`, []string{"request body: has the same entry twice, at 1 and 2"}},
		{"3.0.0", "{type: string, nullable: true, enum: [a]}", "null", nil},
		{"3.1.0", "{if: {properties: {a: {const: 1}}}, then: {required: [b]}, else: {required: [c]}}", `{"a":1}`, []string{"request body b: is missing"}},

		// Forms with names inside of names.
		{"3.0.0", "{type: object, required: [metadata, items], additionalProperties: false, properties: {metadata: {type: object, additionalProperties: {type: string}}, items: {type: array, items: {type: object, properties: {price: {type: string}, n: {type: integer}}}}, expand: {type: array, items: {type: string}}}}",
			"metadata[k]=v&items[0][price]=p&items[0][n]=x&expand[]=a&expand[]=b", []string{"request body items[0].n: must be a whole number, but is text"}},
		{"3.0.0", "{type: object, properties: {payload: {type: object, properties: {a: {type: integer}}}, 'tags[]': {type: array, items: {type: integer}}}}",
			`payload={"a":"1"}&tags[]=1&tags[]=2`, []string{"request body payload.a: must be a whole number, but is text"}},
		{"3.0.0", "{type: object, properties: {l: {type: array, items: {type: object, required: [b]}}}}", "l[][a]=1&l[][b]=2", nil},
	}
	for _, tt := range tests {
		if got := posted(t, tt.version, tt.schema, pets, tt.body); !slices.Equal(got, tt.want) {
			t.Errorf("%s with %s:\n got %q\nwant %q", tt.schema, tt.body, got, tt.want)
		}
	}
}

func TestPathsAsPeopleWriteThem(t *testing.T) {
	spec := mustParse(t, `
openapi: 3.0.0
servers:
  - url: 'https://{c}.saas.example:{port}/{base}'
    variables: {c: {default: demo}, port: {default: '443', enum: ['443', '8443']}, base: {default: api/v2}}
paths:
  /größe/{x}: {get: {}}
  /a b: {get: {}}
  /a/{n}:cancel: {post: {parameters: [{in: path, name: n, schema: {type: integer}}]}}
  /users/me: {put: {}}
  /users/{id}: {get: {parameters: [{in: path, name: id, schema: {type: string, maxLength: 3}}]}}
  /u/{id}: {get: {}}
  /u/{name}: {delete: {}}
  /files/{name}.json: {get: {}}
  /list: {get: {parameters: [{in: query, name: b, explode: false, schema: {type: array, maxItems: 2}}, {in: query, name: on, schema: {type: boolean}}]}}
`)
	for _, tt := range []struct {
		method, url string
		want        []string
	}{
		{"GET", "https://demo.saas.example/api/v2/gr%C3%B6%C3%9Fe/1", nil},
		{"GET", "https://demo.saas.example:8443/api/v2/a%20b", nil},
		{"GET", "https://demo.saas.example/v3/a%20b", nil}, // another value of the variable
		{"POST", "http://localhost/a/5%3Acancel", nil},
		{"POST", "http://localhost/a/x:cancel", []string{"request path n: must be a whole number, but is text"}},
		{"GET", "http://localhost/users/me", nil},
		{"GET", "http://localhost/users/a%2Fb", nil},
		{"GET", "http://localhost/u/1", nil},
		{"DELETE", "http://localhost/u/1", nil},
		{"GET", "http://localhost/files/a.json", nil},
		{"GET", "https://demo.saas.example/api/v2/nothing", []string{"request path: is not in the description"}},
		{"GET", "http://localhost/list?b=a%2Cb,c&on=True", nil},
		{"GET", "http://localhost/list?b=a%2Cb%2Cc&on=yes", []string{"request query b: must have at most 2 entries, but has 3", "request query on: must be true or false, but is text"}},
		{"GET", "http://localhost/list?b=", nil},
	} {
		if got := check(spec, Exchange{Method: tt.method, URL: tt.url}, Hosts{}); !slices.Equal(got, tt.want) {
			t.Errorf("%s %s:\n got %q\nwant %q", tt.method, tt.url, got, tt.want)
		}
	}
}

// What an agent may not see causes no false alarm, and hides nothing else.
func TestMaskedValuesHideOnlyThemselves(t *testing.T) {
	hidden := func(text string) bool { return strings.Contains(text, "[masked, ") }
	spec := mustParse(t, `
openapi: 3.0.0
paths:
  /a:
    post:
      security: [{dpop: []}]
      parameters:
        - {in: header, name: X-Token, schema: {type: array, items: {type: integer}}}
        - {in: cookie, name: sid, required: true, schema: {type: integer}}
        - {in: cookie, name: lang, required: true, schema: {type: string}}
      requestBody: {content: {application/json: {schema: {type: object, required: [username, password], additionalProperties: false, properties: {username: {}, password: {type: string, pattern: '^a'}}}}}}
components: {securitySchemes: {dpop: {type: http, scheme: dpop}}}
`)
	x := Exchange{Method: "POST", URL: "http://localhost/a", Hidden: hidden,
		RequestHeader: with("Content-Type", "application/json", "Authorization", "[masked, 20 chars]", "X-Token", "[masked, 7 chars]", "Cookie", "sid=[masked, 5 chars]"),
		RequestBody:   sent(`{"password":"[masked, 8 chars]","user":"x"}`)}
	want := []string{"request cookie lang: is missing", "request body user: is not in the description, which allows no other fields", "request body username: is missing", "What is masked was not checked."}
	if got := check(spec, x, Hosts{}); !slices.Equal(got, want) {
		t.Errorf("\n got %q\nwant %q", got, want)
	}
}

// A server can answer with anything, and a file can be written by anybody.
// Nothing may end sentreq or keep it busy.
func TestHostileInputFast(t *testing.T) {
	chain := "components:\n  schemas:\n"
	for i := range 30 {
		chain += fmt.Sprintf("    S%d: {allOf: [{$ref: '#/components/schemas/S%[2]d'}, {$ref: '#/components/schemas/S%[2]d'}]}\n", i, i+1)
	}
	chain += "    S30: {type: object}\n"
	self := "components: {schemas: {S0: {required: [a], allOf: [" + strings.TrimSuffix(strings.Repeat("{$ref: '#/components/schemas/S0'}, ", 8), ", ") + "]}}}"
	first := "{$ref: '#/components/schemas/S0'}"
	nested := strings.Repeat(`{"and":[`, 300) + strings.Repeat(`]}`, 300)
	deep := strings.Repeat("[", 9000) + strings.Repeat("]", 9000)
	tests := []struct{ name, schema, rest, body string }{
		{"huge exponent", "{properties: {p: {type: number, minimum: 0, multipleOf: 0.1, maximum: 1e999999999}}}", "", `{"p":1e1000001}`},
		{"huge exponent and a limit", "{properties: {p: {type: number, minimum: 0, multipleOf: 5}}}", "", `{"p":1e1000001}`},
		{"many huge exponents", "{items: {type: integer, enum: [1]}}", "", "[" + strings.Repeat("1e1000000,", 20000) + "1]"},
		{"a wrong type in a long list", "{items: {type: string}}", "", "[" + strings.Repeat("1,", 4_000_000) + "1]"},
		{"a long list", "{items: {type: integer, minimum: 0}}", "", "[" + strings.Repeat("1,", 4_000_000) + "1]"},
		{"entries that are all equal", "{uniqueItems: true}", "", "[" + strings.Repeat(`{"a":[1]},`, 800_000) + "1]"},
		{"forms within forms", "{$ref: '#/components/schemas/Filter'}", pets, nested},
		{"parts twice each", first, chain, "{}"},
		{"itself eight times", first, self, "{}"},
		{"many lists", "{$ref: '#/components/schemas/L'}", "components: {schemas: {L: {type: array, uniqueItems: true, items: {$ref: '#/components/schemas/L'}}}}", deep},
		{"a long text", "{pattern: '(a|b)*(a|c)*(a|d)*x$', format: email}", "", `"` + strings.Repeat("a", 8_000_000) + `"`},
		{"many fields", "{additionalProperties: false}", "", fields(300_000)},
	}
	for _, tt := range tests {
		start := time.Now()
		got := posted(t, "3.0.0", tt.schema, tt.rest, tt.body)
		if took := time.Since(start); took > 8*time.Second {
			t.Errorf("%s: took %v", tt.name, took)
		} else {
			t.Logf("%s: %v, %.120q", tt.name, took.Round(time.Millisecond), got)
		}
		if strings.Contains(strings.Join(got, ""), "mistake in sentreq") {
			t.Errorf("%s: %q", tt.name, got)
		}
	}
	start := time.Now()
	spec := mustParse(t, `{"openapi":"3.0.0","paths":{"/`+strings.Repeat("{a}", 20_000)+`":{"get":{}}}}`)
	check(spec, Exchange{Method: "GET", URL: "http://localhost/" + strings.Repeat("a", 50_000)}, Hosts{})
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("a path with many names took %v", took)
	}
}

func fields(n int) string {
	var out strings.Builder
	out.WriteByte('{')
	for i := range n {
		fmt.Fprintf(&out, `"f%d":1,`, i)
	}
	return out.String() + `"z":1}`
}

// Any value can stand anywhere in a file.
func TestMutatedDescriptions(t *testing.T) {
	base, err := decode([]byte(shop + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	random := rand.New(rand.NewPCG(1, 2))
	strange := []any{nil, true, false, json.Number("1e1000001"), json.Number("-1"), "", "x", "#/", "#/components/schemas/Order", []any{}, map[string]any{}, []any{nil}, map[string]any{"$ref": "#/components/schemas/Order"}}
	var mutate func(any) any
	mutate = func(value any) any {
		if random.IntN(60) == 0 {
			return strange[random.IntN(len(strange))]
		}
		switch value := value.(type) {
		case map[string]any:
			out := make(map[string]any)
			for _, name := range sortedKeys(value) {
				out[name] = mutate(value[name])
			}
			return out
		case []any:
			out := []any{}
			for _, each := range value {
				out = append(out, mutate(each))
			}
			return out
		}
		return value
	}
	bodies := []string{`{"product":"x","quantity":1e1000001,"address":{},"parts":[{"product":"ab"}],"colour":1}`, `[]`, `name=a&codes[]=1&codes[0][1]=2`, `{"type":"card"}`}
	parsed := 0
	for range 3000 {
		doc, ok := mutate(base).(map[string]any)
		if !ok {
			continue
		}
		doc["openapi"] = "3.0.0"
		data, _ := json.Marshal(doc)
		spec, err := Parse(data)
		if err != nil {
			if strings.Contains(err.Error(), "mistake in sentreq") {
				t.Fatalf("%v\n%s", err, data)
			}
			continue
		}
		parsed++
		for i, path := range []string{"/orders", "/orders/1?limit=x&ids=1,2&status=a&status=b", "/login", "/pay"} {
			for _, method := range []string{"GET", "POST"} {
				for _, kind := range []string{"application/json", "application/x-www-form-urlencoded"} {
					x := Exchange{Method: method, URL: "http://localhost/v1" + path, RequestHeader: with("Content-Type", kind, "Cookie", "a=1; b"), RequestBody: sent(bodies[i]),
						Status: 200, ResponseHeader: with("Content-Type", "application/json", "X-Total", "a,b"), ResponseBody: sent(bodies[3-i])}
					if got := check(spec, x, Hosts{Any: true}); strings.Contains(strings.Join(got, ""), "mistake in sentreq") {
						t.Fatalf("%s %s: %q\n%s", method, path, got, data)
					}
				}
			}
		}
	}
	if parsed < 500 {
		t.Errorf("only %d of the files could be read, so this proves little", parsed)
	}
}

func TestChecksAtTheSameTime(t *testing.T) {
	spec := mustParse(t, shop)
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			for range 50 {
				x := Exchange{Method: "GET", URL: "http://localhost/orders?shop=A", RequestHeader: with("X-Api-Key", "k")}
				if got := check(spec, x, Hosts{}); len(got) != 1 {
					t.Errorf("%q", got)
				}
			}
		})
	}
	all.Wait()
}

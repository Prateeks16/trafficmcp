package openapi

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const shop = `
openapi: 3.0.3
info: {title: Shop, version: 1.0.0}
servers:
  - url: https://api.shop.example/v1
  - url: https://{region}.shop.example:8443/v1/
security:
  - key: []
  - token: []
paths:
  /orders:
    parameters:
      - {name: X-Trace, in: header, schema: {type: string, format: uuid}}
    get:
      parameters:
        - {name: limit, in: query, schema: {type: integer, minimum: 1, maximum: 100}}
        - {name: status, in: query, schema: {type: array, items: {type: string, enum: [open, paid]}}}
        - {name: ids, in: query, explode: false, schema: {type: array, maxItems: 2, items: {type: integer}}}
        - {name: shop, in: query, required: true, schema: {$ref: '#/components/schemas/Code'}}
      responses:
        200:
          description: ok
          headers:
            X-Total: {required: true, schema: {type: integer}}
          content:
            application/json:
              schema: {type: array, items: {$ref: '#/components/schemas/Order'}}
    post:
      requestBody: {$ref: '#/components/requestBodies/NewOrder'}
      responses:
        '201':
          description: ok
          content: {application/json: {schema: {$ref: '#/components/schemas/Order'}}}
        4XX: {description: no}
  /orders/{id}:
    get:
      security: []
      parameters:
        - {name: id, in: path, required: true, schema: {type: integer}}
      responses: {default: {description: any}}
  /orders/latest:
    get:
      security: [{}]
      responses: {default: {description: any}}
  /login:
    post:
      security: []
      requestBody:
        content:
          application/x-www-form-urlencoded:
            schema:
              type: object
              required: [name, password]
              properties:
                name: {type: string}
                password: {type: string, minLength: 12}
                remember: {type: boolean}
                codes: {type: array, items: {type: integer}}
      responses: {default: {description: any}}
  /pay:
    post:
      security: []
      requestBody:
        content:
          application/json:
            schema:
              oneOf:
                - type: object
                  required: [type, number]
                  properties: {type: {enum: [card]}, number: {type: string, pattern: '^(?!0)[0-9]+$'}}
                - type: object
                  required: [type, iban]
                  properties: {type: {enum: [bank]}, iban: {type: string}}
      responses: {default: {description: any}}
components:
  securitySchemes:
    key: {type: apiKey, in: header, name: X-Api-Key}
    token: {type: http, scheme: bearer}
  requestBodies:
    NewOrder:
      required: true
      content: {application/json: {schema: {$ref: '#/components/schemas/Order'}}}
  schemas:
    Code: {type: string, pattern: '^[a-z]+$'}
    Order:
      type: object
      required: [id, product, quantity]
      additionalProperties: false
      properties:
        id: {type: integer, readOnly: true}
        secret: {type: string, writeOnly: true}
        product: {type: string, minLength: 2, example: {$ref: other.yaml}}
        quantity: {type: integer, minimum: 0, exclusiveMinimum: true}
        price: {type: number, multipleOf: 0.01}
        note: {type: string, nullable: true}
        due: {type: string, format: date}
        address: {nullable: true, allOf: [{$ref: '#/components/schemas/Address'}]}
        parts: {type: array, items: {$ref: '#/components/schemas/Order'}}
    Address:
      type: object
      required: [city]
      properties: {city: {type: string}}
`

func mustParse(t *testing.T, text string) *Spec {
	t.Helper()
	spec, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func sent(text string) Body { return Body{Text: text, Size: int64(len(text))} }

// with makes headers out of names and values.
func with(pairs ...string) http.Header {
	header := make(http.Header)
	for i := 0; i < len(pairs); i += 2 {
		header.Add(pairs[i], pairs[i+1])
	}
	return header
}

// check returns everything that Check says, one line each.
func check(s *Spec, x Exchange, wanted Hosts) []string {
	result := s.Check(x, wanted)
	if result == nil {
		return []string{"not ours"}
	}
	var lines []string
	for _, problem := range result.Problems {
		lines = append(lines, problem.String())
	}
	return append(lines, result.Notes...)
}

func TestCheckRequest(t *testing.T) {
	spec := mustParse(t, shop)
	const json = "application/json"
	post := func(text string) Exchange {
		return Exchange{Method: "POST", URL: "https://api.shop.example/v1/orders", RequestHeader: with("X-Api-Key", "k", "Content-Type", json), RequestBody: sent(text)}
	}
	get := func(path string) Exchange {
		return Exchange{Method: "GET", URL: "https://api.shop.example/v1" + path, RequestHeader: with("authorization", "bearer k")}
	}
	form := func(text string) Exchange {
		return Exchange{Method: "POST", URL: "http://localhost:3000/login", RequestHeader: with("Content-Type", "application/x-www-form-urlencoded"), RequestBody: sent(text)}
	}
	pay := func(text string) Exchange {
		return Exchange{Method: "POST", URL: "http://127.0.0.1/v1/pay", RequestHeader: with("Content-Type", json+"; charset=utf-8"), RequestBody: sent(text)}
	}
	tests := []struct {
		name string
		x    Exchange
		want []string
	}{
		{"right", post(`{"product":"lamp","quantity":2,"note":null,"address":null,"price":29.9}`), nil},
		{"text for a number", post(`{"product":"lamp","quantity":"2"}`), []string{"request body quantity: must be a whole number, but is text"}},
		{"many at once", post(`{"product":"x","quantity":0,"due":"soon","address":{},"parts":[{"product":"ab"}],"colour":1}`), []string{
			"request body address.city: is missing",
			"request body colour: is not in the description, which allows no other fields",
			"request body due: must be a date such as 2027-01-31",
			"request body parts[0].quantity: is missing",
			"request body product: must have at least 2 characters, but has 1",
			"request body quantity: must be more than 0",
		}},
		{"decimals", post(`{"product":"lamp","quantity":1.5,"price":0.001}`), []string{
			"request body price: must be a multiple of 0.01", "request body quantity: must be a whole number, but is one with decimals"}},
		{"no object", post(`[]`), []string{"request body: must be an object, but is a list"}},
		{"no JSON", post(`{"product":`), []string{"request body: is not valid JSON"}},
		{"no body", post(""), []string{"request body: is missing"}},
		{"other type", Exchange{Method: "POST", URL: "https://eu.shop.example:8443/v1/orders", RequestHeader: with("X-Api-Key", "k", "Content-Type", "text/plain"), RequestBody: sent("x")},
			[]string{"request header Content-Type: is not one that the description has. It has application/json"}},
		{"no type", Exchange{Method: "POST", URL: "https://api.shop.example/v1/orders", RequestHeader: with("X-Api-Key", "k"), RequestBody: sent(`{"quantity":1}`)},
			[]string{"request header Content-Type: is missing. It has application/json", "request body product: is missing"}},
		{"no credentials", Exchange{Method: "GET", URL: "https://api.shop.example/v1/orders?shop=a"},
			[]string{"request credentials: are missing. It needs the header X-Api-Key, or the header Authorization with Bearer"}},
		{"query", get("/orders?limit=500&status=open&status=lost&ids=1,2,3&limt=3"), []string{
			"request query limit: must be at most 100", "request query status [1]: must be one of \"open\", \"paid\"",
			"request query ids: must have at most 2 entries, but has 3", "request query shop: is missing", "request query limt: is not in the description"}},
		{"query types", get("/orders?limit=ten&ids=1,b&shop=A1"), []string{
			"request query limit: must be a whole number, but is text", "request query ids [1]: must be a whole number, but is text",
			"request query shop: must match the pattern ^[a-z]+$"}},
		{"right query", get("/orders?limit=10&status=open&status=paid&ids=1,2&shop=main"), nil},
		{"path", get("/orders/abc"), []string{"request path id: must be a whole number, but is text"}},
		{"the exact path first", get("/orders/latest"), nil},
		{"method", Exchange{Method: "DELETE", URL: "https://api.shop.example/v1/orders"}, []string{"request method: is not described for /orders, which has GET, POST"}},
		{"unknown path", get("/order"), []string{"request path: is not in the description"}},
		{"slash", get("/orders/"), []string{"request path: is not in the description, but /orders is. Only the slash at the end differs"}},
		{"preflight", Exchange{Method: "OPTIONS", URL: "https://api.shop.example/v1/orders"}, []string{"not ours"}},
		{"header", Exchange{Method: "GET", URL: "https://api.shop.example/v1/orders?shop=a", RequestHeader: with("X-Api-Key", "k", "X-Trace", "1")}, []string{"request header X-Trace: must be a UUID"}},
		{"another server", Exchange{Method: "GET", URL: "https://other.example/v1/orders"}, []string{"not ours"}},
		{"another port", Exchange{Method: "GET", URL: "https://api.shop.example:9/v1/orders"}, []string{"not ours"}},
		{"unknown path here", Exchange{Method: "GET", URL: "http://localhost/other"}, []string{"not ours"}},
		{"form", form("name=12&remember=maybe&codes=1&codes=x"), []string{
			"request body codes[1]: must be a whole number, but is text", "request body password: is missing", "request body remember: must be true or false, but is text"}},
		{"right form", form("name=12&password=123456789012&remember=true&codes=1"), nil},
		{"the form that is meant", pay(`{"type":"card"}`), []string{"request body number: is missing"}},
		{"an expression that Go cannot read", pay(`{"type":"card","number":"0"}`), nil},
		{"no form", pay(`{"type":"cash"}`), []string{"request body: fits none of the 2 forms that the description allows"}},
		{"cut off", Exchange{Method: "POST", URL: "http://127.0.0.1/v1/pay", RequestHeader: with("Content-Type", json), RequestBody: Body{Text: "{", Size: 9, Missing: "it was captured only in part"}},
			[]string{"The body of the request was not checked, because it was captured only in part."}},
	}
	for _, tt := range tests {
		if got := check(spec, tt.x, Hosts{}); !slices.Equal(got, tt.want) {
			t.Errorf("%s:\n got %q\nwant %q", tt.name, got, tt.want)
		}
	}
	elsewhere := Exchange{Method: "GET", URL: "https://test.other.example/v1/orders/x"}
	for _, wanted := range []Hosts{{Any: true}, {Patterns: []string{"*.other.example"}}} {
		if got := check(spec, elsewhere, wanted); len(got) != 1 || !strings.Contains(got[0], "path id") {
			t.Errorf("%+v: %q", wanted, got)
		}
	}
}

func TestCheckResponse(t *testing.T) {
	spec := mustParse(t, shop)
	tests := []struct {
		method, query string
		status        int
		header        http.Header
		body          string
		want          []string
	}{
		{"GET", "?shop=a", 200, with("X-Total", "1", "Content-Type", "application/json"), `[{"id":1,"product":"lamp","quantity":1}]`, nil},
		{"GET", "?shop=a", 200, with("X-Total", "many", "Content-Type", "application/json"), `[{"product":"lamp","quantity":1}]`,
			[]string{"response header X-Total: must be a whole number, but is text", "response body [0].id: is missing"}},
		{"GET", "?shop=a", 200, with("Content-Type", "text/html"), `<p>`,
			[]string{"response header X-Total: is missing", "response header Content-Type: is not one that the description has. It has application/json"}},
		{"GET", "?shop=a", 200, with("X-Total", "1"), "", []string{"response body: is missing"}},
		{"GET", "?shop=a", 404, nil, "", []string{"response status 404: is not in the description"}},
		{"GET", "?shop=a", 502, nil, "", nil},
		{"HEAD", "?shop=a", 200, with("X-Total", "1", "Content-Type", "application/json"), "", nil},
		{"POST", "", 422, nil, `whatever`, nil},
	}
	for _, tt := range tests {
		x := Exchange{Method: tt.method, URL: "http://localhost:1/orders" + tt.query, RequestHeader: with("X-Api-Key", "k"),
			Status: tt.status, ResponseHeader: tt.header, ResponseBody: sent(tt.body)}
		if tt.method == "POST" {
			x.RequestHeader.Set("Content-Type", "application/json")
			x.RequestBody = sent(`{"product":"lamp","quantity":1,"secret":"s"}`)
		}
		if got := check(spec, x, Hosts{}); !slices.Equal(got, tt.want) {
			t.Errorf("%s %d %s:\n got %q\nwant %q", tt.method, tt.status, tt.body, got, tt.want)
		}
	}
}

// An agent can write the description. With a pattern for each letter, it could
// ask for a secret, if masked values were judged.
func TestMaskedValuesCauseNoProblems(t *testing.T) {
	spec := mustParse(t, shop)
	hidden := func(text string) bool { return strings.Contains(text, "[masked, ") }
	x := Exchange{Method: "POST", URL: "http://localhost/login", RequestHeader: with("Content-Type", "application/x-www-form-urlencoded"),
		RequestBody: sent("name=a&password=[masked, 3 chars]&remember=[masked, 3 chars]&codes=x"), Hidden: hidden}
	want := []string{"request body codes[0]: must be a whole number, but is text", "What is masked was not checked."}
	if got := check(spec, x, Hosts{}); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestVersion31(t *testing.T) {
	spec := mustParse(t, `{"openapi":"3.1.0","info":{"title":"x"},"paths":{"/a":{"post":{"requestBody":{"content":{"application/*":{"schema":{
		"type":["object","null"],"$defs":{"n":{"type":"integer","exclusiveMinimum":5}},
		"properties":{"a":{"$ref":"#/paths/~1a/post/requestBody/content/application~1*/schema/$defs/n","maximum":9},"b":{"const":"x"},"nullable":{"type":"string"},"c":{"type":["string","number"]}}}}}}}}}}`)
	x := Exchange{Method: "POST", URL: "http://localhost/a", RequestHeader: with("Content-Type", "application/json"), RequestBody: sent(`{"a":10,"b":"y","nullable":null,"c":true}`)}
	want := []string{"request body a: must be at most 9", `request body b: must be "x"`, "request body c: must be text or a number, but is true or false", "request body nullable: must be text, but is null"}
	if got := check(spec, x, Hosts{}); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseMistakes(t *testing.T) {
	bomb := "openapi: 3.0.0\na: &a [x,x,x,x,x,x,x,x,x,x]\n"
	for c := 'b'; c < 'k'; c++ {
		bomb += fmt.Sprintf("%c: &%c [%s]\n", c, c, strings.TrimSuffix(strings.Repeat("*"+string(c-1)+",", 10), ","))
	}
	for text, want := range map[string]string{
		"":     "no OpenAPI description",
		"[1]":  "no OpenAPI description",
		"a: [": "not valid YAML or JSON, see line 1", "openapi: 3.0.0\na: *hunter2": "not valid YAML or JSON",
		"swagger: '2.0'":            "Swagger 2.0",
		"openapi: 4.0.0":            "only OpenAPI 3.0",
		"openapi: 3.1":              "no paths",
		"openapi: 3.0.0\npaths: {}": "no paths",
		"openapi: 3.0.0\npaths: {/a: {$ref: a.yaml}}": "another file",
		bomb:                            "too large",
		"openapi: 3.0.0\na: &a {b: *a}": "too",
	} {
		_, err := Parse([]byte(text))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60q: %v, want %q", text, err, want)
		}
	}
}

// A mistake in one schema must not hide the others, and none may crash us.
func TestStrangeDescriptions(t *testing.T) {
	spec := mustParse(t, `
openapi: 3.0.0
paths:
  /bad: {post: {requestBody: {content: {application/json: {schema: {type: whatever}}}}}}
  /circle: {post: {requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/A'}}}}}}
  /gone: {post: {requestBody: {$ref: '#/components/nothing'}, parameters: [{$ref: '#/x'}, 7, {in: path, name: q}], responses: 5}}
  /odd: {post: 7, get: {security: 3, parameters: {a: 1}, responses: [1], requestBody: []}}
components:
  schemas:
    A: {$ref: '#/components/schemas/B'}
    B: {$ref: '#/components/schemas/A'}
`)
	for _, path := range []string{"/bad", "/circle", "/gone", "/odd"} {
		for _, method := range []string{"GET", "POST"} {
			x := Exchange{Method: method, URL: "http://localhost" + path, RequestHeader: with("Content-Type", "application/json"), RequestBody: sent(`{}`), Status: 200, ResponseBody: sent(`{}`)}
			got := check(spec, x, Hosts{})
			if path == "/bad" && method == "POST" && !strings.Contains(strings.Join(got, "\n"), "schema in the description is not valid") {
				t.Errorf("%s: %q", path, got)
			}
		}
	}
}

func TestFilesReadAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api.yaml")
	var files Files
	for i, name := range []string{"/a", "/b"} {
		os.WriteFile(path, []byte("openapi: 3.0.0\npaths: {"+name+": {get: {}}}"), 0o600)
		os.Chtimes(path, time.Time{}, time.Unix(int64(1000+i), 0))
		first, err := files.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if again, _ := files.Open(path); again != first {
			t.Error("an unchanged file was read again")
		}
		if got := check(first, Exchange{Method: "GET", URL: "http://localhost" + name}, Hosts{}); len(got) != 0 {
			t.Errorf("%s: %q", name, got)
		}
	}
	if _, err := files.Open(t.TempDir()); err == nil {
		t.Error("no error for a folder")
	}
}

// Descriptions of large services have thousands of schemas.
func TestLargeDescription(t *testing.T) {
	var text strings.Builder
	text.WriteString("openapi: 3.0.0\npaths:\n")
	const n = 3000
	for i := range n {
		fmt.Fprintf(&text, "  /p%d: {post: {requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/S%d'}}}}}}\n", i, i)
	}
	text.WriteString("components:\n  schemas:\n")
	for i := range n {
		fmt.Fprintf(&text, "    S%d: {type: object, properties: {a: {type: string}, next: {$ref: '#/components/schemas/S%d'}}}\n", i, (i+1)%n)
	}
	start := time.Now()
	spec := mustParse(t, text.String())
	parsed := time.Since(start)
	x := Exchange{Method: "POST", URL: "http://localhost/p5", RequestHeader: with("Content-Type", "application/json"), RequestBody: sent(`{"next":{"next":{"a":1}}}`)}
	if got := check(spec, x, Hosts{}); len(got) != 1 || !strings.Contains(got[0], "next.next.a") {
		t.Errorf("%q", got)
	}
	t.Logf("parsed in %v, all in %v", parsed, time.Since(start))
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("took %v", took)
	}
}

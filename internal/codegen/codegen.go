// Package codegen writes a captured request as a small program in Python,
// JavaScript or Go. Every part of a request comes from outside, so all of them
// become string literals, and none can add code of its own.
package codegen

import (
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"github.com/Prateeks16/sentreq/internal/curl"
)

// Request is what the program sends.
type Request struct {
	Method, URL string
	Headers     []string // lines like "Accept: */*"
	Body        string   // in UTF-8

	// A body that does not fit into the code comes from a file instead. BodyFrom
	// says where somebody gets that, and is empty if the caller explains it.
	BodyFile, BodyFrom string
	Encodings          []string // the compression of that file, as in Content-Encoding
}

type header struct{ name, value string }

// headers leaves out what the program works out by itself.
func (r Request) headers() (out []header, hasType bool) {
	for _, line := range r.Headers {
		name, value, _ := strings.Cut(line, ": ")
		// Each of these asks for the compression that it can undo.
		if curl.Skips(name) || name == "Accept-Encoding" {
			continue
		}
		hasType = hasType || name == "Content-Type"
		// A dictionary has each name only once.
		if n := len(out) - 1; n >= 0 && out[n].name == name {
			separator := ", "
			if name == "Cookie" {
				separator = "; "
			}
			out[n].value += separator + value
			continue
		}
		out = append(out, header{name, value})
	}
	if len(r.Encodings) > 0 {
		out = append(out, header{"Content-Encoding", strings.Join(r.Encodings, ", ")})
	}
	return out, hasType
}

func (r Request) hasBody() bool { return r.Body != "" || r.BodyFile != "" }

// Write returns the program. The language is python, javascript or go.
func Write(language string, r Request) (string, error) {
	if !strings.HasPrefix(r.URL, "http://") && !strings.HasPrefix(r.URL, "https://") {
		return "", fmt.Errorf("only curl can repeat a request to this address, and not code in %s", language)
	}
	// These clean up an address such as /a/../b, and would send another one.
	if language != "go" && curl.HasDots(r.URL) {
		return "", fmt.Errorf("%s would change the dots in the path of this address. Use curl or go", language)
	}
	switch language {
	case "python":
		return python(r), nil
	case "javascript":
		return javaScript(r)
	case "go":
		return golang(r), nil
	}
	return "", fmt.Errorf("the language must be curl, python, javascript or go, not %.20q", language)
}

func python(r Request) string {
	var out strings.Builder
	out.WriteString("import requests  # pip install requests\n\n")
	where(&out, "#", r)
	quote := func(text string) string { return literal(text, `\x%02x`, `\u%04x`, `\U%08x`) }
	headers, _ := r.headers()
	fmt.Fprintf(&out, "response = requests.request(\n    %s,\n    %s,\n", quote(r.Method), quote(r.URL))
	if len(headers) > 0 {
		out.WriteString("    headers={\n")
		for _, h := range headers {
			value := quote(h.value)
			if strings.ContainsFunc(h.value, func(r rune) bool { return r > 0xff }) {
				value += ".encode()" // as text, it may only have Latin letters
			}
			fmt.Fprintf(&out, "        %s: %s,\n", quote(h.name), value)
		}
		out.WriteString("    },\n")
	}
	if r.BodyFile != "" {
		fmt.Fprintf(&out, "    data=open(%s, \"rb\").read(),\n", quote(r.BodyFile))
	} else if r.Body != "" {
		fmt.Fprintf(&out, "    data=%s.encode(),\n", quote(r.Body))
	}
	out.WriteString("    allow_redirects=False,\n)\nprint(response.status_code)\nprint(response.text)\n")
	return out.String()
}

func javaScript(r Request) (string, error) {
	if r.hasBody() && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		return "", fmt.Errorf("fetch in JavaScript cannot send a body with %s. Use curl, python or go", r.Method)
	}
	if r.Method == http.MethodTrace {
		return "", fmt.Errorf("fetch in JavaScript cannot send %s. Use curl, python or go", r.Method)
	}
	var out strings.Builder
	quote := func(text string) string { return literal(text, `\x%02x`, `\u%04x`, `\u{%x}`) }
	if r.BodyFile != "" {
		out.WriteString("import { readFile } from 'node:fs/promises';\n\n")
	}
	where(&out, "//", r)
	headers, hasType := r.headers()
	fmt.Fprintf(&out, "const response = await fetch(%s, {\n  method: %s,\n", quote(r.URL), quote(r.Method))
	if len(headers) > 0 {
		out.WriteString("  headers: [\n")
		for _, h := range headers {
			if h.name == "Expect" || h.name == "Keep-Alive" || h.name == "Upgrade" {
				continue // fetch refuses them
			}
			fmt.Fprintf(&out, "    [%s, %s],\n", quote(h.name), quote(h.value))
		}
		out.WriteString("  ],\n")
	}
	switch {
	case r.BodyFile != "":
		fmt.Fprintf(&out, "  body: await readFile(%s),\n", quote(r.BodyFile))
	case r.Body != "" && hasType:
		fmt.Fprintf(&out, "  body: %s,\n", quote(r.Body))
	case r.Body != "":
		// For text, fetch would claim that it is text/plain.
		fmt.Fprintf(&out, "  body: new TextEncoder().encode(%s),\n", quote(r.Body))
	}
	out.WriteString("  redirect: 'manual',\n});\nconsole.log(response.status);\nconsole.log(await response.text());\n")
	return out.String(), nil
}

func golang(r Request) string {
	var out strings.Builder
	quote := func(text string) string { return literal(text, `\x%02x`, `\u%04x`, `\U%08x`) }
	imports, body := []string{"fmt", "io", "log", "net/http"}, "nil"
	if r.BodyFile != "" {
		imports, body = []string{"bytes", "fmt", "io", "log", "net/http", "os"}, "bytes.NewReader(body)"
	} else if r.Body != "" {
		imports, body = append(imports, "strings"), "strings.NewReader("+quote(r.Body)+")"
	}
	fmt.Fprintf(&out, "package main\n\nimport (\n\t\"%s\"\n)\n\nfunc main() {\n", strings.Join(imports, "\"\n\t\""))
	const check = "\tif err != nil {\n\t\tlog.Fatal(err)\n\t}\n"
	if r.BodyFile != "" {
		if r.BodyFrom != "" {
			out.WriteString("\t")
		}
		where(&out, "//", r)
		fmt.Fprintf(&out, "\tbody, err := os.ReadFile(%s)\n%s", quote(r.BodyFile), check)
	}
	fmt.Fprintf(&out, "\treq, err := http.NewRequest(%s, %s, %s)\n%s", quote(r.Method), quote(r.URL), body, check)
	headers, _ := r.headers()
	for _, h := range headers {
		fmt.Fprintf(&out, "\treq.Header.Set(%s, %s)\n", quote(h.name), quote(h.value))
	}
	// Transport.RoundTrip follows no redirects.
	out.WriteString("\tres, err := http.DefaultTransport.RoundTrip(req)\n" + check +
		"\tdefer res.Body.Close()\n\ttext, err := io.ReadAll(res.Body)\n" + check +
		"\tfmt.Println(res.Status)\n\tfmt.Println(string(text))\n}\n")
	return out.String()
}

func where(out *strings.Builder, comment string, r Request) {
	if r.BodyFrom != "" {
		fmt.Fprintf(out, "%s Save the body as %s first, from %s\n", comment, r.BodyFile, r.BodyFrom)
	}
}

// literal writes a string for a program, in double quotes. The formats are for
// characters that nobody can see, or that change the direction of the text
// around them. With those, code could look like something else than it is.
func literal(text, short, long, longest string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range text {
		switch {
		case r == '"' || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\r':
			out.WriteString(`\r`)
		case unicode.IsPrint(r):
			out.WriteRune(r)
		case r < 0x80:
			fmt.Fprintf(&out, short, r)
		case r > 0xffff:
			fmt.Fprintf(&out, longest, r)
		default:
			fmt.Fprintf(&out, long, r)
		}
	}
	out.WriteByte('"')
	return out.String()
}

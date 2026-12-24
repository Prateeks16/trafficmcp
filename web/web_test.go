package web

import (
	"io/fs"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// readUI returns every file of the UI by its name.
func readUI(t *testing.T) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := fs.WalkDir(uiFiles(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(uiFiles(), name)
		files[name] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// Captured pages contain scripts, such as <script>alert(1)</script> or
// <img onerror=...>. They can only run in our page if our code treats captured
// text as HTML or as code. These are all the ways to do that.
func TestNoTextBecomesMarkup(t *testing.T) {
	forbidden := regexp.MustCompile(`(?i)innerHTML|outerHTML|insertAdjacentHTML|document\.write|createContextualFragment|` +
		`DOMParser|setHTML|srcdoc|\beval\b|new Function|javascript:|setAttribute\('(on|href|src|style)`)
	scripts := 0
	for name, content := range readUI(t) {
		if found := forbidden.FindString(content); found != "" {
			t.Errorf("%s contains %q", name, found)
		}
		if strings.HasSuffix(name, ".js") {
			scripts++
		}
	}
	if scripts == 0 {
		t.Error("found no scripts, so this test proves nothing")
	}
}

// The Content-Security-Policy blocks scripts and styles inside of the HTML.
func TestNoInlineCode(t *testing.T) {
	inline := regexp.MustCompile(`(?i)<script[^>]*>[^<]|<style|\sstyle=|\son[a-z]+=`)
	if found := inline.FindString(readUI(t)["index.html"]); found != "" {
		t.Errorf("index.html contains %q, which the browser will block", found)
	}
}

// The UI has to work without the internet.
func TestNothingFromOtherServers(t *testing.T) {
	for name, content := range readUI(t) {
		if name == "fonts/OFL.txt" {
			continue // a license, which no page loads
		}
		// This one is only a name that SVG files must contain.
		content = strings.ReplaceAll(content, "http://www.w3.org/2000/svg", "")
		if found := regexp.MustCompile(`https?://\S+|(src|href)="//\S+|url\(["']?//\S+`).FindString(content); found != "" {
			t.Errorf("%s contains the address %q", name, found)
		}
	}
}

// The scripts have tests of their own, which need Node.js.
func TestScripts(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is not installed")
	}
	if out, err := exec.Command(node, "--test", "testdata/api.test.mjs", "testdata/compare.test.mjs", "testdata/detail.test.mjs", "testdata/edits.test.mjs", "testdata/message.test.mjs", "testdata/model.test.mjs", "testdata/network.test.mjs", "testdata/rules.test.mjs").CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

func TestHandler(t *testing.T) {
	tests := []struct {
		method, path string
		wantStatus   int
		wantType     string
	}{
		{"GET", "/", 200, "text/html; charset=utf-8"},
		{"GET", "/app.js", 200, "text/javascript; charset=utf-8"},
		{"GET", "/style.css", 200, "text/css; charset=utf-8"},
		{"GET", "/icon.svg", 200, "image/svg+xml"},
		{"GET", "/fonts/geist.woff2", 200, "font/woff2"},
		{"GET", "/fonts/OFL.txt", 200, "text/plain; charset=utf-8"},
		{"GET", "/nothing.js", 404, "text/plain; charset=utf-8"},
		{"GET", "/api/nothing", 404, "text/plain; charset=utf-8"},
		{"GET", "/../web.go", 404, "text/plain; charset=utf-8"},
		{"POST", "/", 405, "text/plain; charset=utf-8"},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		Handler().ServeHTTP(rec, httptest.NewRequest(tt.method, "http://localhost"+tt.path, nil))
		if got := rec.Header().Get("Content-Type"); rec.Code != tt.wantStatus || got != tt.wantType {
			t.Errorf("%s %s = %d, %q; want %d, %q", tt.method, tt.path, rec.Code, got, tt.wantStatus, tt.wantType)
		}
	}
}

// Every file that a page, style or script asks for must be there.
func TestLinksBetweenFiles(t *testing.T) {
	links := regexp.MustCompile(`(?:src|href)="([^"]+)"|from '\./([^']+)'|url\("([^"]+)"\)`)
	files := readUI(t)
	for name, content := range files {
		for _, match := range links.FindAllStringSubmatch(content, -1) {
			target := match[1] + match[2] + match[3] // only one of them is set
			if _, ok := files[target]; !ok {
				t.Errorf("%s needs %s, which does not exist", name, target)
			}
		}
	}
}

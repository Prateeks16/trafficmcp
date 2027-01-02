package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	idPattern   = regexp.MustCompile(`\sid="([^"]+)"`)
	linkPattern = regexp.MustCompile(`\s(?:href|src|srcset)="([^"]+)"`)
)

// Every link within the site has to lead somewhere, also to a heading.
func TestLinks(t *testing.T) {
	out := t.TempDir()
	if err := build("..", out); err != nil {
		t.Fatal(err)
	}
	links := 0
	for _, name := range []string{"index.html", "guide/index.html", "changelog/index.html", "404.html"} {
		html, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range linkPattern.FindAllStringSubmatch(string(html), -1) {
			if strings.Contains(match[1], ":") {
				continue
			}
			links++
			path, fragment, _ := strings.Cut(match[1], "#")
			target := filepath.Join(out, filepath.Dir(name), path)
			if rest, found := strings.CutPrefix(path, "/trafficmcp/"); found {
				target = filepath.Join(out, rest)
			} else if path == "" {
				target = filepath.Join(out, name)
			}
			if info, err := os.Stat(target); err == nil && info.IsDir() {
				target = filepath.Join(target, "index.html")
			}
			content, err := os.ReadFile(target)
			if err != nil {
				t.Errorf("%s: the link %s leads nowhere", name, match[1])
				continue
			}
			if fragment != "" && !hasID(string(content), fragment) {
				t.Errorf("%s: there is no heading for %s", name, match[1])
			}
		}
	}
	if links < 50 {
		t.Errorf("only %d links found", links)
	}
}

func hasID(html, id string) bool {
	for _, match := range idPattern.FindAllStringSubmatch(html, -1) {
		if match[1] == id {
			return true
		}
	}
	return false
}

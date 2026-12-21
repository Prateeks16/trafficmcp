package main

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestReleaseNotices(t *testing.T) {
	notices, err := os.ReadFile("../../THIRD_PARTY_NOTICES.txt")
	if err != nil {
		t.Fatal(err)
	}
	lines := make(map[string]bool)
	for _, line := range strings.Split(string(notices), "\n") {
		lines[strings.TrimSuffix(line, "\r")] = true
	}
	if !lines["Go standard library"] {
		t.Error("missing the Go standard library notice")
	}
	if !lines["SIL OPEN FONT LICENSE Version 1.1 - 26 February 2007"] {
		t.Error("missing the license of the fonts in web/ui/fonts")
	}
	checked := make(map[string]bool)
	for _, system := range []string{"windows", "darwin", "linux"} {
		for _, arch := range []string{"amd64", "arm64"} {
			cmd := exec.CommandContext(t.Context(), "go", "list", "-buildvcs=false", "-deps",
				"-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}", "./cmd/trafficmcp")
			cmd.Dir = "../.."
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+system, "GOARCH="+arch)
			// Go reports downloads on stderr, so keep that apart from the list.
			var messages bytes.Buffer
			cmd.Stderr = &messages
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%s/%s: %v\n%s", system, arch, err, &messages)
			}
			for line := range bytes.SplitSeq(out, []byte{'\n'}) {
				module := strings.TrimSpace(string(line))
				if module != "" && !checked[module] && !lines["Module: "+module] {
					t.Errorf("%s/%s: missing notice for %s", system, arch, module)
				}
				checked[module] = true
			}
		}
	}
}

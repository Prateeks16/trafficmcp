package main

import (
	"runtime/debug"
	"testing"
)

func TestVersionText(t *testing.T) {
	build := func(version string, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Version: version}, Settings: settings}
	}
	revision := debug.BuildSetting{Key: "vcs.revision", Value: "abc123"}
	time := debug.BuildSetting{Key: "vcs.time", Value: "2027-01-02T10:00:00Z"}
	for _, test := range []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"go install", build("v0.1.1"), "0.1.1"},
		{"checkout", build("(devel)", revision, time), "dev (commit abc123, built 2027-01-02T10:00:00Z)"},
		{"no time", build("v0.1.1", revision), "0.1.1 (commit abc123)"},
		{"test binary", build(""), "dev"},
		{"no information", nil, "dev"},
	} {
		if got := versionText(test.info); got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}

	version, commit, date = "0.1.1", "def456", "2027-01-03"
	defer func() { version, commit, date = "", "", "" }()
	if got, want := versionText(build("v9.9.9", revision, time)), "0.1.1 (commit def456, built 2027-01-03)"; got != want {
		t.Errorf("release: %q, want %q", got, want)
	}
}

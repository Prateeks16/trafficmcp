package main

import (
	"cmp"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

// A release sets these with -ldflags. They are empty in all other builds.
var version, commit, date string

func printVersion() {
	info, _ := debug.ReadBuildInfo()
	fmt.Printf("trafficmcp %s\n%s %s/%s\n", versionText(info), runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

// versionNumber is like 0.1.0, or dev. Without the value of a release, it uses
// what "go install ...@v0.1.0" notes in the program.
func versionNumber(info *debug.BuildInfo) string {
	if version != "" {
		return version
	}
	if info == nil || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}

// versionText describes this build. A build from a checkout has the commit from
// what Go notes in the program.
func versionText(info *debug.BuildInfo) string {
	commit, date := commit, date
	if info != nil {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				commit = cmp.Or(commit, setting.Value)
			case "vcs.time":
				date = cmp.Or(date, setting.Value)
			}
		}
	}
	text := versionNumber(info)
	switch {
	case commit != "" && date != "":
		text += fmt.Sprintf(" (commit %s, built %s)", commit, date)
	case commit != "":
		text += fmt.Sprintf(" (commit %s)", commit)
	}
	return text
}

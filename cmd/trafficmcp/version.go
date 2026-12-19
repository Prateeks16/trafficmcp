package main

import (
	"fmt"
	"runtime"
)

var (
	version = "dev"
	commit  = "dev"
	date    = "dev"
)

func printVersion() {
	fmt.Printf("trafficmcp %s (commit %s, built %s)\n%s %s/%s\n", version, commit, date, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

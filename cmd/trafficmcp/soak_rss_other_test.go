//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func processRSS() (int64, error) {
	pid := strconv.Itoa(os.Getpid())
	data, err := exec.Command("ps", "-o", "rss=", "-p", pid).Output()
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	return n * 1024, err
}

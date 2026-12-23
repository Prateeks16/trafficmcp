//go:build !windows

package main

import (
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// rss returns the resident set size of a process in bytes.
func rss(pid int) (int64, error) {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, err
	}
	kb, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return kb * 1024, err
}

var epoch = time.Now()

func ticks() int64 { return int64(time.Since(epoch)) }

func since(start int64) time.Duration { return time.Duration(ticks() - start) }

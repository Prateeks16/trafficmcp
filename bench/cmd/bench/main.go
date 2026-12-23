// Command bench runs the trafficmcp benchmark.
//
//	go run ./cmd/bench list
//	go run ./cmd/bench selftest              check every task without an agent
//	go run ./cmd/bench prepare <task> <dir>  make a task folder to look at
//	go run ./cmd/bench check <task> <dir>    grade a task folder
//	go run ./cmd/bench run [flags]           let agents solve the tasks
//	go run ./cmd/bench report [dir]          rewrite results.md from results.jsonl
//	go run ./cmd/bench speed [flags]         measure what the proxy adds
//
// Run it from the bench folder. See README.md.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	root, err := benchRoot()
	if err != nil {
		fatal(err)
	}
	tasks, err := loadTasks(root)
	if err != nil {
		fatal(err)
	}
	args := os.Args[2:]
	switch os.Args[1] {
	case "list":
		for _, t := range tasks {
			fmt.Printf("%-20s %-7s %-6s %s\n", t.ID, t.App, t.Difficulty, t.Title)
		}
	case "prepare", "check", "solve":
		if len(args) != 2 {
			usage()
		}
		ts, err := pick(tasks, args[0])
		if err != nil || len(ts) != 1 {
			fatal(fmt.Errorf("name one task: %v", err))
		}
		dir, err := filepath.Abs(args[1])
		if err != nil {
			fatal(err)
		}
		switch os.Args[1] {
		case "prepare":
			err = prepare(root, ts[0], dir)
		case "solve":
			err = solve(ts[0], dir)
		case "check":
			var v verdict
			v, err = check(root, ts[0], dir)
			if err == nil {
				printVerdict(v)
			}
		}
		if err != nil {
			fatal(err)
		}
	case "selftest":
		if err := selftest(root, tasks, args); err != nil {
			fatal(err)
		}
	case "run":
		if err := runCommand(root, tasks, args); err != nil {
			fatal(err)
		}
	case "report":
		dir := filepath.Join(root, "results")
		if len(args) > 0 {
			dir = args[0]
		}
		if err := writeReport(dir); err != nil {
			fatal(err)
		}
	case "speed":
		if err := speedCommand(root, args); err != nil {
			fatal(err)
		}
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: bench list | selftest [tasks] | prepare|check|solve <task> <dir> | run [flags] | report [dir] | speed [flags]")
	os.Exit(2)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "bench:", err)
	os.Exit(1)
}

func printVerdict(v verdict) {
	fmt.Printf("tests: %v\nrepro: %v\nsolved: %v\n", v.TestsOK, v.ReproOK, v.Solved)
	if !v.TestsOK {
		fmt.Println("---- test output (end)\n" + v.TestOutput)
	}
	fmt.Println("---- repro output\n" + v.ReproOut)
}

// benchRoot finds the bench folder: the one whose go.mod is this module.
func benchRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && len(data) > 0 && string(data[:len("module trafficmcp/bench")]) == "module trafficmcp/bench" {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run this inside the bench folder")
		}
		dir = parent
	}
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// selftest proves every task is fair without running an agent:
//  1. the visible tests of the bugged folder pass (they give nothing away);
//  2. the bugged folder fails the check;
//  3. after the reference fix, it passes the check.
func selftest(root string, tasks []*task, args []string) error {
	names := "all"
	if len(args) > 0 {
		names = args[0]
	}
	tasks, err := pick(tasks, names)
	if err != nil {
		return err
	}
	base, err := os.MkdirTemp("", "trafficmcp-bench-selftest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(base)

	results := make([]string, len(tasks))
	failed := make([]bool, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Go(func() {
			start := time.Now()
			msg, ok := selftestOne(root, t, filepath.Join(base, t.ID))
			results[i], failed[i] = fmt.Sprintf("(%.0f s) %s", time.Since(start).Seconds(), msg), !ok
		})
	}
	wg.Wait()
	bad := 0
	for i, t := range tasks {
		status := "ok  "
		if failed[i] {
			status = "FAIL"
			bad++
		}
		fmt.Printf("%s %-20s %s\n", status, t.ID, results[i])
	}
	if bad > 0 {
		return fmt.Errorf("%d of %d tasks failed the self-test", bad, len(tasks))
	}
	return nil
}

func selftestOne(root string, t *task, dir string) (string, bool) {
	if err := prepare(root, t, dir); err != nil {
		return err.Error(), false
	}
	if out, err := runIn(dir, 4*time.Minute, nil, "go", "test", "-count=1", "-timeout=120s", "./..."); err != nil {
		return "visible tests fail on the bugged app:\n" + tail(out, 20), false
	}
	if out, err := runIn(dir, 2*time.Minute, nil, "go", "vet", "./..."); err != nil {
		return "go vet fails on the bugged app:\n" + tail(out, 20), false
	}
	before, err := check(root, t, dir, true)
	if err != nil {
		return err.Error(), false
	}
	if before.TestsOK || before.ReproOK {
		return fmt.Sprintf("the bug is not caught (tests ok %v, repro ok %v)", before.TestsOK, before.ReproOK), false
	}
	if err := solve(t, dir); err != nil {
		return err.Error(), false
	}
	after, err := check(root, t, dir)
	if err != nil {
		return err.Error(), false
	}
	if !after.Solved {
		return fmt.Sprintf("the reference fix does not pass (tests ok %v, repro ok %v)\n%s\n%s", after.TestsOK, after.ReproOK, after.TestOutput, after.ReproOut), false
	}
	return "bug caught by tests and repro: " + lastLine(before.ReproOut), true
}

func lastLine(s string) string {
	s = tail(s, 1)
	if len(s) > 90 {
		s = s[:90] + "..."
	}
	return s
}

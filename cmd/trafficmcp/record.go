package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/archive"
	"github.com/Prateeks16/trafficmcp/internal/engine"
	"github.com/Prateeks16/trafficmcp/internal/filter"
	"github.com/Prateeks16/trafficmcp/internal/osint"
	"github.com/Prateeks16/trafficmcp/internal/redact"
	"github.com/Prateeks16/trafficmcp/internal/store"
)

// These exit codes say that something went wrong around the command, and not in
// it. Other programs that run a command, such as env and docker, use the same.
const (
	exitOurs     = 125 // trafficmcp itself failed
	exitNotRun   = 126 // the command is there, but could not be started
	exitNotFound = 127
	exitSignal   = 128 // plus the number of the signal that ended the command
)

// settleLimit is how long to wait, after the command has ended, for exchanges
// that are not in the store yet.
const settleLimit = 3 * time.Second

type recordOptions struct {
	settings
	har       string
	local     bool
	unmaskAll bool
	command   []string
}

// record is "trafficmcp record": it runs a command with a proxy of its own, and
// saves what the command sent and received. It returns the exit code. All
// messages go to stderr, because the output of the command belongs to it.
func record(ctx context.Context, args []string) int {
	options, err := parseRecord(args)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		return exitOurs // the flag package has printed the error
	}
	code, err := options.run(ctx, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "trafficmcp:", err)
	}
	return code
}

func parseRecord(args []string) (*recordOptions, error) {
	o := &recordOptions{settings: settings{listen: "127.0.0.1:0"}} // any free port
	// Not flag.ExitOnError: that exits with 2, which a command can use as well.
	flags := flag.NewFlagSet("record", flag.ContinueOnError)
	flags.Usage = func() {
		fmt.Fprint(flags.Output(), "Usage: trafficmcp record [flags] -- command [args...]\n")
		flags.PrintDefaults()
	}
	flags.StringVar(&o.har, "har", "trafficmcp.har", "save the requests to this `file`; if its name ends in .saz, in the format of Fiddler")
	flags.BoolVar(&o.local, "local", false, "record requests to localhost too")
	flags.BoolVar(&o.unmaskAll, "unmask-all", false, "save raw values, including passwords and tokens")
	o.registerCapture(flags)
	o.registerOutput(flags)
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	o.command = flags.Args()
	if len(o.command) == 0 {
		err := errors.New("there is no command to run")
		fmt.Fprintln(flags.Output(), err)
		flags.Usage()
		return nil, err
	}
	return o, nil
}

func (o *recordOptions) run(ctx context.Context, messages io.Writer) (int, error) {
	// Look for mistakes first. The command can take long, and its requests would
	// be lost if the file could not be saved at the end.
	program, err := exec.LookPath(o.command[0])
	if err != nil {
		return notStarted(err), err
	}
	if err := checkTarget(o.har); err != nil {
		return exitOurs, fmt.Errorf("-har: %w", err)
	}
	command, err := newCommand(program, o.command[1:])
	if err != nil {
		return exitNotRun, err
	}

	proxy, err := newCapture(o.settings)
	if err != nil {
		return exitOurs, err
	}
	defer proxy.close()
	if !o.verbose {
		engine.Silence()
	}
	command.Env, err = o.environment(proxy)
	if err != nil {
		return exitOurs, err
	}
	stopped := make(chan error, 1)
	go func() { stopped <- proxy.proxy.Serve(proxy.proxyListener) }()

	code, err := runCommand(ctx, command)
	if err != nil {
		proxy.proxy.Close()
		return code, err
	}
	unfinished := finish(proxy.proxy)
	if err := <-stopped; !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(messages, "trafficmcp: the proxy stopped too early:", err)
	}
	if err := o.save(proxy.sessions, unfinished, messages); err != nil {
		return exitOurs, fmt.Errorf("-har: %w", err)
	}
	return code, nil
}

// checkTarget finds out whether saveArchive could write this file.
func checkTarget(file string) error {
	if info, err := os.Stat(file); err == nil && info.IsDir() {
		return fmt.Errorf("%s is a folder, and not the name of a file", file)
	}
	folder := filepath.Dir(file)
	info, err := os.Stat(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the folder %s does not exist", folder)
	}
	if err == nil && !info.IsDir() {
		return fmt.Errorf("%s is not a folder", folder)
	}
	// Permissions work differently on each system, so just try.
	trial, err := os.CreateTemp(folder, ".trafficmcp-*")
	if err != nil {
		return err
	}
	return errors.Join(trial.Close(), os.Remove(trial.Name()))
}

// environment is ours plus the variables that "trafficmcp env" prints, and
// without the login of the upstream proxy, which is not for the command. Names
// of variables ignore case on Windows.
func (o *recordOptions) environment(proxy *capture) ([]string, error) {
	bundle, err := proxy.ca.Bundle(osint.SystemRoots)
	if err != nil {
		return nil, err
	}
	env := slices.DeleteFunc(os.Environ(), func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return strings.EqualFold(name, upstreamVariable)
	})
	for _, v := range proxyVars(proxy.proxyListener.Addr().String(), proxy.ca.CertPath(), bundle) {
		if o.local && strings.EqualFold(v.Name, "NO_PROXY") {
			v.Value = ""
		}
		env = append(env, v.Name+"="+v.Value) // the last one of a name counts
	}
	return env, nil
}

// runCommand runs the command to its end and returns its exit code. An error
// means that it did not start.
func runCommand(ctx context.Context, command *exec.Cmd) (int, error) {
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr

	// From here on, a signal is for the command to answer. We only wait for its
	// end, and then still have the HAR to save.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, endSignals()...)
	defer signal.Stop(signals)
	if ctx.Err() != nil {
		return exitOurs, errors.New("interrupted before the command started")
	}
	if err := command.Start(); err != nil {
		return notStarted(err), err
	}
	ended := make(chan struct{})
	go func() {
		command.Wait() // its error only repeats what ProcessState says
		close(ended)
	}()
	for {
		select {
		case s := <-signals:
			passOn(command.Process, s)
		case <-ended:
			return exitCode(command.ProcessState), nil
		}
	}
}

func notStarted(err error) int {
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return exitNotFound
	}
	return exitNotRun
}

func exitCode(state *os.ProcessState) int {
	// On Windows, no signal ever ends a process, and Signaled is always false.
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return exitSignal + int(status.Signal())
	}
	return state.ExitCode()
}

// finish stops the proxy when the last exchanges are stored, and returns how
// many never got there.
func finish(proxy *engine.Engine) int64 {
	unfinished := proxy.Settle(settleLimit)
	// The command may have left a program behind that is still busy. Close ends
	// its connections, and its open exchanges then get stored as failed.
	proxy.Close()
	if unfinished > 0 {
		unfinished = proxy.Settle(time.Second)
	}
	return unfinished
}

func (o *recordOptions) save(sessions *store.Store, unfinished int64, messages io.Writer) error {
	mask := redact.New(o.unmask)
	if o.unmaskAll {
		mask = nil
	}
	recorded := sessions.Since(0)
	err := saveArchive(o.har, func(file io.Writer) error {
		_, err := archive.ForFile(o.har, archive.HAR).Export(recorded, file, filter.Filter{}, mask)
		return err
	})
	if err != nil {
		return err
	}

	failed := 0
	for _, s := range recorded {
		if s.Error != "" || s.Status >= 400 { // as the Overview of the web UI counts
			failed++
		}
	}
	fmt.Fprintf(messages, "trafficmcp: %s, %d failed, saved to %s\n", countRequests(len(recorded)), failed, o.har)
	if dropped := sessions.LastID() - uint64(len(recorded)); dropped > 0 {
		fmt.Fprintf(messages, "trafficmcp: missing: the oldest %s. Raise -max-memory or -max-disk to keep more.\n", countRequests(int(dropped)))
	}
	if unfinished > 0 {
		fmt.Fprintf(messages, "trafficmcp: missing: %s that did not end in time.\n", countRequests(int(unfinished)))
	}
	if o.unmaskAll {
		fmt.Fprintln(messages, "trafficmcp: this file is not masked, and can hold passwords and tokens.")
	}
	if len(recorded) == 0 && !o.local {
		fmt.Fprintln(messages, "trafficmcp: requests to localhost are recorded only with -local.")
	}
	return nil
}

func countRequests(n int) string {
	if n == 1 {
		return "1 request"
	}
	return fmt.Sprintf("%d requests", n)
}

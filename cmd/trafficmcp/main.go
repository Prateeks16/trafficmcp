// Command trafficmcp is an HTTP(S) debugging proxy for coding agents.
//
// "trafficmcp start" runs the proxy, the web UI, the API and the MCP server,
// until Ctrl-C.
// "trafficmcp mcp" is what an agent starts: an MCP server on stdin and stdout.
// "trafficmcp changes" asks a running proxy what it has captured.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/demo"
	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/mcp"
)

const defaultAPI = "127.0.0.1:8889"

const usage = `Usage:
  trafficmcp start   [-listen address] [-api address] [-unmask name]... [-v]
  trafficmcp mcp     [-listen address] [-api address] [-unmask name]... [-v]
  trafficmcp changes [-since id] [-api address]

Run "trafficmcp <command> -h" to see the flags of a command.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	// Ctrl-C ends this context, and with it whatever the command is doing.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var err error
	switch command, args := os.Args[1], os.Args[2:]; command {
	case "start":
		err = start(ctx, args)
	case "mcp":
		err = serveMCP(ctx, args)
	case "changes":
		err = changes(args)
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", command, usage)
		os.Exit(2)
	}
	// After Ctrl-C, some commands report that they were cancelled. That is what
	// the user wanted, and no error.
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "trafficmcp:", err)
		os.Exit(1)
	}
}

// parse reads the flags of a subcommand, and exits if they are wrong.
func parse(flags *flag.FlagSet, args []string) {
	flags.Parse(args) // needs no error check because of flag.ExitOnError
	if flags.NArg() > 0 {
		// Without this, "changes 12" would quietly mean "changes -since 0".
		fmt.Fprintf(flags.Output(), "unexpected argument %q\n", flags.Arg(0))
		flags.Usage()
		os.Exit(2)
	}
}

func start(ctx context.Context, args []string) error {
	var s settings
	flags := flag.NewFlagSet("start", flag.ExitOnError)
	s.register(flags)
	demoCount := flags.Int("demo", -1, "for work on the web UI: start with `N` made-up sessions, and add more")
	hide(flags, "demo")
	parse(flags, args)

	apiListener, err := loopback.Listen(s.api)
	if err != nil {
		return fmt.Errorf("-api: %w", err)
	}
	app, err := newApp(s, apiListener)
	if err != nil {
		return err
	}
	app.printAddresses(os.Stdout)
	if *demoCount >= 0 {
		go demo.Run(ctx, app.sessions, *demoCount)
	}
	return app.serve(ctx)
}

// hide leaves a flag out of the help text, because it is of no use to users.
func hide(flags *flag.FlagSet, name string) {
	flags.Usage = func() {
		shown := flag.NewFlagSet(flags.Name(), flag.ContinueOnError)
		shown.SetOutput(flags.Output())
		flags.VisitAll(func(f *flag.Flag) {
			if f.Name != name {
				shown.Var(f.Value, f.Name, f.Usage)
				shown.Lookup(f.Name).DefValue = f.DefValue // not what the user has just typed
			}
		})
		fmt.Fprintf(flags.Output(), "Usage of %s:\n", flags.Name())
		shown.PrintDefaults()
	}
}

// serveMCP serves an agent on stdin and stdout. The first one also runs the
// proxy. All others find the API port taken, and forward to the one that runs,
// so that everybody sees the same traffic.
//
// Stdout belongs to the MCP protocol here, so all messages go to stderr.
func serveMCP(ctx context.Context, args []string) error {
	var s settings
	flags := flag.NewFlagSet("mcp", flag.ExitOnError)
	s.register(flags)
	parse(flags, args)

	apiListener, err := loopback.Listen(s.api)
	if err != nil {
		if !loopback.IsLoopback(s.api) {
			return fmt.Errorf("-api: %w", err)
		}
		return forwardMCP(ctx, s, err)
	}
	app, err := newApp(s, apiListener)
	if err != nil {
		return err
	}
	app.printAddresses(os.Stderr)

	// If the proxy fails, end the MCP server as well, and report why. The other
	// way round needs no code: when the agent closes stdin, the program ends.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() { cancel(app.serve(ctx)) }()
	err = mcp.ServeStdio(ctx, app.mcp)
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

// forwardMCP connects the agent to the trafficmcp that already runs. If there
// is none, something else has the port, and portErr is the real problem.
func forwardMCP(ctx context.Context, s settings, portErr error) error {
	endpoint := "http://" + s.api + "/mcp"
	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	server, err := mcp.NewForwarder(connectCtx, endpoint)
	if err != nil {
		return fmt.Errorf("-api: %w, and no trafficmcp answers there: %w", portErr, err)
	}

	fmt.Fprintf(os.Stderr, "Using the trafficmcp that already runs at %s.\n", endpoint)
	if len(s.unmask) > 0 {
		fmt.Fprintln(os.Stderr, "Its own flags decide what is masked, so -unmask has no effect here.")
	}
	return mcp.ServeStdio(ctx, server)
}

func changes(args []string) error {
	flags := flag.NewFlagSet("changes", flag.ExitOnError)
	since := flags.Uint64("since", 0, "show only requests after this `id`")
	apiAddr := flags.String("api", defaultAPI, "`address` of the API")
	parse(flags, args)
	return printChanges(os.Stdout, *apiAddr, *since)
}

// printChanges copies the changes feed of a running proxy to out.
func printChanges(out io.Writer, apiAddr string, since uint64) error {
	feed := url.URL{
		Scheme:   "http",
		Host:     apiAddr,
		Path:     "/api/changes",
		RawQuery: fmt.Sprintf("since=%d", since),
	}
	client := &http.Client{Timeout: 10 * time.Second}
	res, err := client.Get(feed.String())
	if err != nil {
		return fmt.Errorf("%w (is \"trafficmcp start\" running?)", err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return fmt.Errorf("the API answered %s: %s", res.Status, strings.TrimSpace(string(message)))
	}
	_, err = io.Copy(out, res.Body)
	return err
}

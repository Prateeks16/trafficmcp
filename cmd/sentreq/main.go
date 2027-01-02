// Command sentreq is an HTTP(S) debugging proxy for coding agents.
//
// "sentreq example" shows a new user what this is for.
// "sentreq start" runs the proxy, the web UI, the API and the MCP server,
// until Ctrl-C.
// "sentreq mcp" is what an agent starts: an MCP server on stdin and stdout.
// "sentreq mcp install" adds that to the settings of the agents.
// "sentreq changes" asks a running proxy what it has captured.
// "sentreq record" runs one command and saves its requests as a file.
//
// The others help to get traffic into the proxy. "sentreq trust" and
// "untrust" are about the CA certificate, "sentreq env" sets up a terminal,
// "sentreq phone" connects an Android device, and "sentreq proxy off"
// restores the system proxy by hand. There is also an internal watchdog.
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
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/Prateeks16/sentreq/internal/archive"
	"github.com/Prateeks16/sentreq/internal/demo"
	"github.com/Prateeks16/sentreq/internal/loopback"
	"github.com/Prateeks16/sentreq/internal/mcp"
)

const (
	defaultListen = "127.0.0.1:8888"
	defaultAPI    = "127.0.0.1:8889"
)

const usage = `Usage:
  sentreq example   try it: find out why a made-up order fails
  sentreq start     run the proxy and the web UI
  sentreq mcp       run the MCP server for an agent, and the proxy if needed
  sentreq mcp install    add sentreq to Claude Code, Codex and Cursor
  sentreq mcp uninstall  remove it from them again
  sentreq changes   list what a running proxy has captured
  sentreq har       export or import a HAR file
  sentreq saz       export or import a SAZ file, the format of Fiddler
  sentreq record    run a command, and save its requests as a HAR or SAZ file
  sentreq version   print build information

  sentreq trust     make this system trust the CA certificate (-status: ask)
  sentreq untrust   remove the CA certificate again
  sentreq env       print the variables that make a terminal use the proxy
  sentreq proxy off restore the system proxy, if sentreq could not
  sentreq phone     run the proxy and connect an Android device
  sentreq phone off restore the Android proxy settings

Rules change traffic: they mock, block, delay or change requests. Make them in
the web UI, or load a file with -rules. They can also pause a request until you
have edited it there. With -allow-changes on "start" or "mcp", agents can make
rules too, and send captured requests again.

The flag -network simulates a slow connection, such as slow-3g, or none at all. The
web UI can change that at any time, under Rules.

The variable SENTREQ_SAZ_PASSWORD has the password for a protected file that
"sentreq saz import" reads.

Calls to language models show as conversations, with their tokens and about what
they cost at list prices. The flag -prices loads other prices from a file.

Run "sentreq <command> -h" to see the flags of a command.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	info, _ := debug.ReadBuildInfo()
	mcp.Version = versionNumber(info)
	// Ctrl-C ends this context, and with it whatever the command is doing.
	ctx, stop := signal.NotifyContext(context.Background(), endSignals()...)
	defer stop()

	var err error
	switch command, args := os.Args[1], os.Args[2:]; command {
	case "example":
		err = example(ctx, args, os.Stdout)
	case "start":
		err = start(ctx, args)
	case "mcp":
		err = serveMCP(ctx, args)
	case "version", "-version":
		printVersion()
	case "har":
		err = archiveCommand(ctx, archive.HAR, args)
	case "saz":
		err = archiveCommand(ctx, archive.SAZ, args)
	case "changes":
		err = changes(args)
	case "record":
		os.Exit(record(ctx, args)) // with the exit code of the command it ran
	case "trust":
		err = trust(args)
	case "untrust":
		err = untrust(args)
	case "env":
		err = env(args)
	case "proxy":
		err = proxyCommand(args)
	case "phone":
		err = phoneCommand(ctx, args)
	case "watchdog":
		err = watchdog(args)
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", command, usage)
		os.Exit(2)
	}
	// After Ctrl-C, some commands report that they were cancelled. That is what
	// the user wanted, and no error.
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "sentreq:", err)
		os.Exit(1)
	}
}

// endSignals are all polite ways to end a program, so that it can still restore
// the system proxy. On Windows, SIGTERM stands for closing the window, logging
// off and shutting down.
func endSignals() []os.Signal {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	// SIGHUP comes when the terminal closes. Who starts us with nohup wants us
	// to go on then.
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	return signals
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
	restoreLeftover(os.Stdout)
	app, err := newApp(s, apiListener)
	if err != nil {
		return err
	}
	defer app.closeListeners()
	app.printAddresses(os.Stdout)
	turnOff, err := app.useSystemProxy(s.systemProxy, os.Stdout)
	if err != nil {
		return fmt.Errorf("-system-proxy: %w", err)
	}
	defer turnOff()
	// The real addresses, because the flags can ask for any free port.
	s.listen, s.api = app.proxyListener.Addr().String(), app.apiListener.Addr().String()
	fmt.Print(nextSteps(app.trusted(), s, detectShell()))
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
	if len(args) > 0 && (args[0] == "install" || args[0] == "uninstall") {
		return mcpSetup(ctx, args[0], args[1:])
	}
	var s settings
	var phone phoneOptions
	flags := flag.NewFlagSet("mcp", flag.ExitOnError)
	s.register(flags)
	usePhone := flags.Bool("phone", false, "connect an Android device until the MCP session ends")
	phone.register(flags)
	flags.BoolVar(&phone.keep, "keep", false, "keep the Android proxy and reverse rule when exiting normally")
	parse(flags, args)
	if *usePhone {
		return mcpWithPhone(ctx, s, phone)
	}

	apiListener, err := loopback.Listen(s.api)
	if err != nil {
		if !loopback.IsLoopback(s.api) {
			return fmt.Errorf("-api: %w", err)
		}
		return forwardMCP(ctx, s, err)
	}
	restoreLeftover(os.Stderr)
	app, err := newApp(s, apiListener)
	if err != nil {
		return err
	}
	defer app.closeListeners()
	app.printAddresses(os.Stderr)
	turnOff, err := app.useSystemProxy(s.systemProxy, os.Stderr)
	if err != nil {
		return fmt.Errorf("-system-proxy: %w", err)
	}
	defer turnOff()

	return app.serveStdio(ctx)
}

// serveStdio ends both servers if either one fails or the MCP client closes
// stdin. The caller then restores any proxy settings it changed.
func (a *app) serveStdio(ctx context.Context) error {
	ctx, cancel := context.WithCancelCause(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		cancel(a.serve(ctx))
	}()
	defer func() {
		cancel(nil)
		<-stopped
	}()
	err := mcp.ServeStdio(ctx, a.mcp)
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

// forwardMCP connects the agent to the sentreq that already runs. If there
// is none, something else has the port, and portErr is the real problem.
func forwardMCP(ctx context.Context, s settings, portErr error) error {
	endpoint := "http://" + s.api + "/mcp"
	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	server, err := mcp.NewForwarder(connectCtx, endpoint)
	if err != nil {
		return fmt.Errorf("-api: %w, and no sentreq answers there: %w", portErr, err)
	}

	fmt.Fprintf(os.Stderr, "Using the sentreq that already runs at %s.\n", endpoint)
	printIgnored(os.Stderr, s)
	return mcp.ServeStdio(ctx, server)
}

// printIgnored names the settings that only the sentreq that already runs
// could follow.
func printIgnored(out io.Writer, s settings) {
	if len(s.unmask) > 0 {
		fmt.Fprintln(out, "Its own flags decide what is masked, so -unmask has no effect here.")
	}
	if s.systemProxy {
		fmt.Fprintln(out, "-system-proxy has no effect here either. Stop that sentreq, and start it with this flag.")
	}
	if s.rules != "" {
		fmt.Fprintln(out, "-rules has no effect here. Import the file in the web UI of that sentreq.")
	}
	if s.network != "" {
		fmt.Fprintln(out, "-network has no effect here. Choose the network in the web UI of that sentreq, under Rules.")
	}
	if s.allowChanges {
		fmt.Fprintln(out, "-allow-changes has no effect here. Whether agents can change traffic depends on how that sentreq was started.")
	}
	if s.openapi != "" {
		fmt.Fprintln(out, "-openapi has no effect here. Stop that sentreq, and start it with this flag, or let the agent pass the file to check_request.")
	}
	if s.prices != "" {
		fmt.Fprintln(out, "-prices has no effect here. Stop that sentreq, and start it with this flag.")
	}
	if s.upstream != "" {
		fmt.Fprintln(out, "-upstream has no effect here. Stop that sentreq, and start it with this flag.")
	} else if os.Getenv(upstreamVariable) != "" {
		fmt.Fprintln(out, upstreamVariable+" has no effect here, unless that sentreq was started with it too.")
	}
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
		return fmt.Errorf("%w (is \"sentreq start\" running?)", err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return fmt.Errorf("the API answered %s: %s", res.Status, strings.TrimSpace(string(message)))
	}
	_, err = io.Copy(out, res.Body)
	return err
}

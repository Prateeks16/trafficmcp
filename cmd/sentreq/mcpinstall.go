package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Prateeks16/sentreq/internal/atomicfile"
)

// mcpName is the name of the entry in the settings of each agent.
const mcpName = "sentreq"

// errExists says that an agent has an entry already. It stays as it is, because
// it can have flags that somebody chose, such as -unmask.
var errExists = errors.New("already there")

// errMissing says that there is no entry to remove.
var errMissing = errors.New("not there")

// agentSetup adds sentreq to the settings of coding agents, and removes it.
type agentSetup struct {
	command   []string // what the agents shall start, without "mcp"
	home      string
	codexHome string // the folder with Codex's config.toml

	copilotHome string // the folder with the mcp-config.json of GitHub Copilot

	dryRun   bool
	out      io.Writer
	lookPath func(name string) (string, error)
	run      func(path string, args ...string) (output string, err error)
}

// An agentClient is one coding agent that we can set up.
type agentClient struct {
	key, name string
	found     func(*agentSetup) bool
	install   func(*agentSetup) error
	uninstall func(*agentSetup) error
}

var agentClients = []agentClient{
	{"claude", "Claude Code", (*agentSetup).hasClaude, (*agentSetup).installClaude, (*agentSetup).uninstallClaude},
	{"codex", "Codex", (*agentSetup).hasCodex, (*agentSetup).installCodex, (*agentSetup).uninstallCodex},
	{"cursor", "Cursor", (*agentSetup).hasCursor, (*agentSetup).installCursor, (*agentSetup).uninstallCursor},
	{"vscode", "VS Code (GitHub Copilot)", (*agentSetup).hasCopilot, (*agentSetup).installCopilot, (*agentSetup).uninstallCopilot},
}

// mcpSetup is "sentreq mcp install" and "sentreq mcp uninstall".
func mcpSetup(ctx context.Context, action string, args []string) error {
	s := agentSetup{out: os.Stdout, lookPath: findProgram}
	flags := flag.NewFlagSet("mcp "+action, flag.ExitOnError)
	flags.BoolVar(&s.dryRun, "dry-run", false, "show what would change, and change nothing")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "Usage: sentreq mcp %s [-dry-run] [claude] [codex] [cursor] [vscode]\nWithout a name, it is for all of these agents that are on this machine.\n", action)
		flags.PrintDefaults()
	}
	flags.Parse(args)

	var err error
	if s.home, err = os.UserHomeDir(); err != nil {
		return err
	}
	if s.codexHome = os.Getenv("CODEX_HOME"); s.codexHome == "" {
		s.codexHome = filepath.Join(s.home, ".codex")
	}
	if s.copilotHome = os.Getenv("COPILOT_HOME"); s.copilotHome == "" {
		s.copilotHome = filepath.Join(s.home, ".copilot")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if action == "install" && strings.Contains(filepath.ToSlash(exe), "/go-build") {
		return errors.New(`"go run" deletes this program when it ends, so no agent could start it. Install it first, with "go install"`)
	}
	if fromPackageCache(exe) {
		s.command = npxCommand(runtime.GOOS)
	} else {
		s.command = []string{stablePath(exe, s.lookPath)}
	}
	s.run = func(path string, args ...string) (string, error) { return runAgent(ctx, s.home, path, args...) }
	return s.setUp(action, flags.Args())
}

// findProgram looks for a program in the PATH only. Windows would look in the
// current folder first, unless this variable is there. cmd.exe follows it too.
func findProgram(name string) (string, error) {
	os.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
	return exec.LookPath(name)
}

// isScript says that cmd.exe runs this file. On Windows, npm installs commands
// this way.
func isScript(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".cmd" || ext == ".bat"
}

// runAgent runs the command of an agent in a folder, and returns all that it
// prints.
func runAgent(ctx context.Context, dir, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	// In the folder of a project, Codex would also report the entries of that
	// project, which are not the ones that we change.
	cmd.Dir = dir
	// A program that the command has started can keep the output open.
	cmd.WaitDelay = 2 * time.Second
	// cmd.exe misreads a line with quotes around both the command and an
	// argument, as for two paths with spaces. The bare name needs no quotes, and
	// findProgram has found it in the PATH, so cmd.exe does too.
	if isScript(path) {
		cmd.Args[0] = filepath.Base(path)
	}
	output, err := cmd.CombinedOutput()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // the command itself went well
	}
	return string(output), err
}

// stablePath prefers the path that a terminal finds, if it leads to the same
// program. Homebrew, for one, has a link there that stays the same, while the
// real path has the version in it and is gone after an update.
func stablePath(exe string, lookPath func(string) (string, error)) string {
	linked, err := lookPath("sentreq")
	if err != nil || !filepath.IsAbs(linked) {
		return exe
	}
	a, errA := os.Stat(exe)
	b, errB := os.Stat(linked)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return exe
	}
	return linked
}

// fromPackageCache says that npx, or its like in pnpm and Bun, has put this
// program into a folder that can be gone tomorrow.
func fromPackageCache(exe string) bool {
	for part := range strings.SplitSeq(filepath.ToSlash(exe), "/") {
		if part == "_npx" || part == "dlx" || strings.HasPrefix(part, "dlx-") || strings.HasPrefix(part, "bunx-") {
			return true
		}
	}
	return false
}

// npxCommand lets npx find the program each time. On Windows, npx is a script,
// which many agents can only start with cmd.exe.
func npxCommand(goos string) []string {
	command := []string{"npx", "-y", "sentreq"}
	if goos == "windows" {
		command = append([]string{"cmd", "/c"}, command...)
	}
	return command
}

// setUp installs or uninstalls for the named agents, or for all that it finds.
// A problem with one of them does not stop the others.
func (s *agentSetup) setUp(action string, names []string) error {
	for _, name := range names {
		if !slices.ContainsFunc(agentClients, func(c agentClient) bool { return c.key == name }) {
			return fmt.Errorf("unknown agent %q. Known are claude, codex, cursor and vscode, and flags come before them", name)
		}
	}
	var failed []error
	tried, added := 0, false
	for _, client := range agentClients {
		if len(names) > 0 && !slices.Contains(names, client.key) || len(names) == 0 && !client.found(s) {
			continue
		}
		tried++
		change, done := client.install, "added"
		if action == "uninstall" {
			change, done = client.uninstall, "removed"
		}
		err := change(s)
		switch {
		case errors.Is(err, errExists):
			fmt.Fprintf(s.out, "%s: has sentreq already, so nothing changed. To set it up anew, run \"sentreq mcp uninstall %s\" first.\n", client.name, client.key)
		case errors.Is(err, errMissing):
			fmt.Fprintf(s.out, "%s: has no sentreq, so nothing changed.\n", client.name)
		case err != nil:
			failed = append(failed, fmt.Errorf("%s: %w", client.name, err))
		case !s.dryRun:
			fmt.Fprintf(s.out, "%s: %s.\n", client.name, done)
			added = added || action == "install"
		}
	}
	if tried == 0 {
		fmt.Fprintln(s.out, "Found none of Claude Code, Codex, Cursor and VS Code with GitHub Copilot on this machine.")
		if action == "install" {
			fmt.Fprintf(s.out, "Most other agents read an entry like this:\n\n%s\n", manualEntry(s.entry()))
		}
	}
	if added {
		fmt.Fprint(s.out, "\nRestart agents that are running. They see the requests of programs that use the\nproxy. \"sentreq env -h\" shows how to do that for a terminal.\n")
	}
	return errors.Join(failed...)
}

// manualEntry is what somebody can paste into the settings of an agent.
func manualEntry(entry any) string {
	text, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{mcpName: entry}}, "", "  ")
	return string(text)
}

type mcpEntry struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

func (s *agentSetup) entry() mcpEntry {
	return mcpEntry{s.command[0], append(slices.Clone(s.command[1:]), "mcp")}
}

// addArgs are the arguments for the command of an agent that adds our entry.
func (s *agentSetup) addArgs(args ...string) []string {
	args = append(args, mcpName, "--")
	return append(append(args, s.command...), "mcp")
}

// Claude Code and Codex have commands of their own for this, which know best
// where their settings are.

func (s *agentSetup) has(program string) bool {
	_, err := s.lookPath(program)
	return err == nil
}

func errNoCommand(program string) error {
	return fmt.Errorf("the command %q is not in the PATH", program)
}

// call runs the command of an agent, or only shows it. The error has what the
// command printed.
func (s *agentSetup) call(program string, args ...string) (string, error) {
	path, err := s.lookPath(program)
	if err != nil {
		return "", errNoCommand(program)
	}
	// These mean something to cmd.exe, some of them even in quotes. It would pass
	// on another path, or run a part of it.
	if isScript(path) && strings.ContainsAny(strings.Join(args, ""), "&|<>^%\"") {
		return "", fmt.Errorf("Windows cannot pass the path %s on to it, because of a special character. Move sentreq to another folder, or add this entry by hand:\n%s", s.command[0], manualEntry(s.entry()))
	}
	if s.dryRun {
		line := program
		for _, arg := range args {
			if strings.Contains(arg, " ") {
				arg = `"` + arg + `"`
			}
			line += " " + arg
		}
		fmt.Fprintln(s.out, "Would run:", line)
		return "", nil
	}
	output, err := s.run(path, args...)
	if err != nil {
		return output, fmt.Errorf("%s %s: %w\n%s", program, strings.Join(args, " "), err, strings.TrimSpace(output))
	}
	return output, nil
}

func (s *agentSetup) hasClaude() bool { return s.has("claude") }

func (s *agentSetup) installClaude() error {
	// The scope "user" counts for all projects.
	output, err := s.call("claude", s.addArgs("mcp", "add", "--scope", "user")...)
	if err == nil && s.dryRun {
		fmt.Fprintln(s.out, "  That keeps an entry that is there already.")
	}
	if err != nil && strings.Contains(output, "already exists") {
		return errExists
	}
	return err
}

func (s *agentSetup) uninstallClaude() error {
	output, err := s.call("claude", "mcp", "remove", "--scope", "user", mcpName)
	if strings.Contains(output, "No MCP server named") {
		return errMissing
	}
	return err
}

func (s *agentSetup) hasCodex() bool { return s.has("codex") }

func (s *agentSetup) codexConfig() string { return filepath.Join(s.codexHome, "config.toml") }

// codexHeader starts our part of config.toml.
const codexHeader = "[mcp_servers." + mcpName + "]"

// codexEntry says whether Codex has an entry for us.
func (s *agentSetup) codexEntry() (bool, error) {
	path, err := s.lookPath("codex")
	if err != nil {
		return false, errNoCommand("codex")
	}
	output, err := s.run(path, "mcp", "get", mcpName)
	if err != nil && !strings.Contains(output, "No MCP server named") {
		return false, fmt.Errorf("codex mcp get %s: %w\n%s", mcpName, err, strings.TrimSpace(output))
	}
	return err == nil, nil
}

func (s *agentSetup) installCodex() error {
	// "codex mcp add" would replace an entry without a word.
	if found, err := s.codexEntry(); err != nil {
		return err
	} else if found {
		return errExists
	}
	if _, err := s.call("codex", s.addArgs("mcp", "add")...); err != nil {
		return err
	}
	if s.dryRun {
		fmt.Fprintf(s.out, "Would set tool_timeout_sec = 130 for it in %s\n", s.codexConfig())
		return nil
	}
	if err := s.raiseCodexTimeout(); err != nil {
		fmt.Fprintf(s.out, "Codex: could not set tool_timeout_sec = 130 in %s (%v). Without it, Codex stops wait_for_request after 60 seconds.\n", s.codexConfig(), err)
	}
	return nil
}

// raiseCodexTimeout lets wait_for_request take its 120 seconds. Codex stops a
// tool after 60, and its command has no flag for that.
func (s *agentSetup) raiseCodexTimeout() error {
	return editFile(s.codexConfig(), func(config []byte) ([]byte, error) {
		at, found := afterLine(config, codexHeader)
		if !found {
			return nil, errors.New("the new entry is not in it")
		}
		return slices.Insert(config, at, []byte("tool_timeout_sec = 130\n")...), nil
	})
}

// afterLine finds the start of the line after the given one.
func afterLine(text []byte, line string) (at int, found bool) {
	for each := range bytes.Lines(text) {
		at += len(each)
		if string(bytes.TrimSpace(each)) == line && bytes.HasSuffix(each, []byte("\n")) {
			return at, true
		}
	}
	return 0, false
}

func (s *agentSetup) uninstallCodex() error {
	if found, err := s.codexEntry(); err != nil {
		return err
	} else if !found {
		return errMissing
	}
	_, err := s.call("codex", "mcp", "remove", mcpName)
	return err
}

// Cursor has no such command, so we edit its file.

func (s *agentSetup) cursorConfig() string { return filepath.Join(s.home, ".cursor", "mcp.json") }

func (s *agentSetup) hasCursor() bool {
	info, err := os.Stat(filepath.Dir(s.cursorConfig()))
	return err == nil && info.IsDir()
}

func (s *agentSetup) installCursor() error {
	if !s.hasCursor() {
		return fmt.Errorf("there is no folder %s. Start Cursor once first", filepath.Dir(s.cursorConfig()))
	}
	return s.addTo(s.cursorConfig(), s.entry())
}

func (s *agentSetup) uninstallCursor() error { return s.removeFrom(s.cursorConfig()) }

// VS Code and Copilot CLI read the same file. VS Code also has an mcp.json of its
// own, but only for an old kind of chat that it is about to drop.

func (s *agentSetup) copilotConfig() string { return filepath.Join(s.copilotHome, "mcp-config.json") }

func (s *agentSetup) hasCopilot() bool {
	info, err := os.Stat(s.copilotHome)
	return err == nil && info.IsDir()
}

func (s *agentSetup) installCopilot() error {
	if !s.hasCopilot() {
		return fmt.Errorf("there is no folder %s. Start a chat with GitHub Copilot in VS Code once first", s.copilotHome)
	}
	return s.addTo(s.copilotConfig(), struct {
		Type string `json:"type"`
		mcpEntry
		Tools []string `json:"tools"`
	}{"stdio", s.entry(), []string{"*"}})
}

func (s *agentSetup) uninstallCopilot() error { return s.removeFrom(s.copilotConfig()) }

// addTo adds our entry to a file with a list of servers.
func (s *agentSetup) addTo(path string, entry any) error {
	return s.editServers(path, entry, func(servers jsonObject) (jsonObject, error) {
		if servers.index(mcpName) >= 0 {
			return nil, errExists
		}
		text, err := json.Marshal(entry)
		return append(servers, jsonMember{name: mcpName, value: text}), err
	})
}

func (s *agentSetup) removeFrom(path string) error {
	return s.editServers(path, s.entry(), func(servers jsonObject) (jsonObject, error) {
		i := servers.index(mcpName)
		if i < 0 {
			return nil, errMissing
		}
		return slices.Delete(servers, i, i+1), nil
	})
}

// editServers changes the list of servers, and keeps everything else in the file.
func (s *agentSetup) editServers(path string, entry any, change func(jsonObject) (jsonObject, error)) error {
	return editFile(path, func(config []byte) ([]byte, error) {
		// Comments, for one, would get lost, so such a file is not for us to write.
		unreadable := func(err error) error {
			return fmt.Errorf("cannot read %s as JSON (%w), so it was not changed. The entry for it is:\n%s", path, err, manualEntry(entry))
		}
		if len(bytes.TrimSpace(config)) == 0 {
			config = []byte("{}")
		}
		var all, servers jsonObject
		if err := json.Unmarshal(config, &all); err != nil {
			return nil, unreadable(err)
		}
		i := all.index("mcpServers")
		if i < 0 {
			i, all = len(all), append(all, jsonMember{name: "mcpServers", value: []byte("{}")})
		}
		if err := json.Unmarshal(all[i].value, &servers); err != nil {
			return nil, unreadable(err)
		}
		servers, err := change(servers)
		if err != nil {
			return nil, err
		}
		if s.dryRun {
			fmt.Fprintf(s.out, "Would change the entry %q in %s\n", mcpName, path)
			return nil, nil
		}
		all[i].value = servers.text()
		var indented bytes.Buffer
		err = json.Indent(&indented, all.text(), "", "  ")
		indented.WriteByte('\n')
		return indented.Bytes(), err
	})
}

// editFile replaces the content of a file, which need not exist yet. It does
// nothing if change returns nil.
func editFile(path string, change func([]byte) ([]byte, error)) error {
	// Some people keep their settings elsewhere, with a link here. The link stays.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	} else if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s is a link that leads nowhere, so it was not changed", path)
	}
	content, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content, err = change(content)
	if err != nil || content == nil {
		return err
	}
	return atomicfile.Write(path, content)
}

// A jsonObject keeps its members in their order, and their values as they were
// written. A Go map would sort them.
type jsonObject []jsonMember

type jsonMember struct {
	name  string
	raw   []byte // the name as it was written, with its quotes; empty for a new one
	value json.RawMessage
}

func (o jsonObject) index(name string) int {
	return slices.IndexFunc(o, func(m jsonMember) bool { return m.name == name })
}

func (o *jsonObject) UnmarshalJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return errors.Join(errors.New("there is no object where one belongs"), err)
	}
	*o = nil
	for decoder.More() {
		before := decoder.InputOffset()
		name, err := decoder.Token()
		if err != nil {
			return err
		}
		member := jsonMember{name: name.(string)} // the names of an object are always strings
		member.raw = bytes.TrimLeft(data[before:decoder.InputOffset()], ", \t\r\n")
		if o.index(member.name) >= 0 {
			return fmt.Errorf("it has %q twice", member.name)
		}
		if err := decoder.Decode(&member.value); err != nil {
			return err
		}
		*o = append(*o, member)
	}
	return nil
}

// text is the object as JSON. json.Marshal would write each & in the values of
// other servers as \u0026.
func (o jsonObject) text() []byte {
	text := []byte{'{'}
	for i, member := range o {
		if i > 0 {
			text = append(text, ',')
		}
		name := member.raw
		if len(name) == 0 {
			name, _ = json.Marshal(member.name) // a string cannot fail
		}
		text = append(append(append(text, name...), ':'), member.value...)
	}
	return append(text, '}')
}

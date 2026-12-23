package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// result is one agent run on one task, a line of results.jsonl.
type result struct {
	Task         string    `json:"task"`
	Agent        string    `json:"agent"`
	Mode         string    `json:"mode"` // "trafficmcp" or "plain"
	Model        string    `json:"model,omitempty"`
	Started      time.Time `json:"started"`
	Seconds      float64   `json:"seconds"`
	Solved       bool      `json:"solved"`
	TestsOK      bool      `json:"tests_ok"`
	ReproOK      bool      `json:"repro_ok"`
	TestOutput   string    `json:"test_output,omitempty"`  // end of the failed test run
	ReproOutput  string    `json:"repro_output,omitempty"` // end of the failed reproducer run
	InputTokens  int64     `json:"input_tokens"`           // not cached
	CachedTokens int64     `json:"cached_tokens"`          // read from or written to the prompt cache
	OutputTokens int64     `json:"output_tokens"`
	TotalTokens  int64     `json:"total_tokens"`
	ToolCalls    int       `json:"tool_calls"`
	ProxyCalls   int       `json:"proxy_calls"` // calls to trafficmcp's MCP tools
	Turns        int       `json:"turns,omitempty"`
	CostUSD      float64   `json:"cost_usd,omitempty"` // what Claude Code reports; on a subscription nothing is billed
	AgentError   string    `json:"agent_error,omitempty"`
	Answer       string    `json:"answer,omitempty"`
	Log          string    `json:"log"`
}

const isolation = "This is an isolated benchmark task. Work only inside this folder, and ignore any standing instructions about shared session files, memory or other projects."

func prompt(t *task, withProxy bool, repro string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "This folder holds the source of a Go program. A bug report came in:\n\n> %s\n\n", strings.ReplaceAll(t.Report, "\n", "\n> "))
	b.WriteString("`./repro` (repro.exe on Windows) reproduces it: it builds the program from this folder, runs the scenario and prints `ok` once the problem is gone. Its source is not available, like a customer's app. The program's logs are in `logs/`.\n\n")
	fmt.Fprintf(&b, "Its last run printed:\n\n```\n%s\n```\n\n", strings.TrimSpace(repro))
	if withProxy {
		b.WriteString("trafficmcp, an HTTP debugging proxy, is running. It captured every request and response of that run, and captures each new `./repro` run. Its MCP tools (server `trafficmcp`) show that traffic.\n\n")
	}
	b.WriteString("Find the cause and fix it in the program's source. Do not change `repro` or the existing tests. When `./repro` prints `ok`, stop and reply with one or two sentences naming the cause.\n\n")
	b.WriteString(isolation)
	return b.String()
}

func runCommand(root string, tasks []*task, args []string) error {
	flags := flag.NewFlagSet("run", flag.ExitOnError)
	agents := flags.String("agent", "claude", "agents to run: claude, codex, or both")
	modes := flags.String("mode", "both", "trafficmcp, plain, or both")
	names := flags.String("task", "all", "comma-separated task IDs, or all")
	repeat := flags.Int("n", 1, "runs of each task, agent and mode")
	out := flags.String("out", filepath.Join(root, "results"), "folder for results.jsonl, results.md and logs")
	timeout := flags.Duration("timeout", 15*time.Minute, "time limit of one agent run")
	model := flags.String("model", "", "model to ask the agent for (default: the agent's own default)")
	tmcp := flags.String("trafficmcp", "", "trafficmcp program to use (default: build it from this repository)")
	codexSandbox := flags.String("codex-sandbox", "workspace-write", "Codex sandbox: workspace-write or danger-full-access")
	keep := flags.Bool("keep", false, "keep the task folders after each run")
	dry := flags.Bool("dry", false, "do everything but start the agent, and record nothing: checks the setup without using any agent")
	flags.Parse(args)

	selected, err := pick(tasks, *names)
	if err != nil {
		return err
	}
	agentList, err := splitChoice(*agents, "claude", "codex")
	if err != nil {
		return err
	}
	modeList, err := splitChoice(*modes, "trafficmcp", "plain")
	if err != nil {
		return err
	}
	for _, a := range agentList {
		if _, err := exec.LookPath(a); err != nil && !*dry {
			return fmt.Errorf("%s is not installed or not in PATH", a)
		}
	}
	if err := os.MkdirAll(filepath.Join(*out, "logs"), 0o755); err != nil {
		return err
	}
	proxyExe := *tmcp
	if proxyExe == "" && contains(modeList, "trafficmcp") {
		proxyExe = filepath.Join(root, ".cache", exe("trafficmcp"))
		fmt.Println("building trafficmcp ...")
		if err := goBuild(filepath.Dir(root), proxyExe, "./cmd/trafficmcp"); err != nil {
			return err
		}
	}

	total := len(selected) * len(agentList) * len(modeList) * *repeat
	n := 0
	for i := 0; i < *repeat; i++ {
		for j, t := range selected {
			for _, agent := range agentList {
				// Take turns at which mode goes first, so that neither gains
				// from the time of day or a warm cache.
				order := slices.Clone(modeList)
				if (i+j)%2 == 1 {
					slices.Reverse(order)
				}
				for _, mode := range order {
					n++
					fmt.Printf("[%d/%d] %s, %s, %s ... ", n, total, t.ID, agent, mode)
					r, err := runOne(root, t, agent, mode, runOptions{
						out: *out, timeout: *timeout, model: *model, proxyExe: proxyExe,
						codexSandbox: *codexSandbox, keep: *keep, dry: *dry,
					})
					if err != nil {
						fmt.Println("error:", err)
						continue
					}
					if *dry {
						fmt.Printf("%s; graded unsolved as expected: %v\n", r.AgentError, !r.Solved)
						continue
					}
					fmt.Printf("solved %v, %d tokens, %d tool calls (%d trafficmcp), %.0f s\n", r.Solved, r.TotalTokens, r.ToolCalls, r.ProxyCalls, r.Seconds)
					if err := appendResult(*out, r); err != nil {
						return err
					}
				}
			}
		}
	}
	if *dry {
		return nil
	}
	return writeReport(*out)
}

type runOptions struct {
	out, model, proxyExe, codexSandbox string
	timeout                            time.Duration
	keep, dry                          bool
}

func runOne(root string, t *task, agent, mode string, o runOptions) (*result, error) {
	started := time.Now()
	id := fmt.Sprintf("%s-%s-%s-%s", started.Format("20060102-150405"), t.ID, agent, mode)
	dir := filepath.Join(os.TempDir(), "trafficmcp-bench", id)
	if err := prepare(root, t, dir); err != nil {
		return nil, err
	}
	if !o.keep {
		defer os.RemoveAll(dir)
	}

	withProxy := mode == "trafficmcp"
	var proxy *trafficmcp
	reproEnv := []string{"REPRO_PROXY="}
	if withProxy {
		var err error
		proxy, err = startTrafficmcp(o.proxyExe, filepath.Join(o.out, "logs", id+"-trafficmcp.log"))
		if err != nil {
			return nil, err
		}
		defer proxy.stop()
		reproEnv = []string{"REPRO_PROXY=" + proxy.proxyURL}
	}
	reproOut, _ := runIn(dir, 2*time.Minute, reproEnv, filepath.Join(dir, exe("repro")))

	r := &result{Task: t.ID, Agent: agent, Mode: mode, Model: o.model, Started: started,
		Log: filepath.Join("logs", id+".jsonl")}
	logPath := filepath.Join(o.out, r.Log)
	text := prompt(t, withProxy, reproOut)
	if err := os.WriteFile(filepath.Join(o.out, "logs", id+"-prompt.md"), []byte(text), 0o644); err != nil {
		return nil, err
	}

	agentStart := time.Now()
	var err error
	switch {
	case o.dry:
		err = errors.New("dry run: repro sent " + proxy.captured() + " through trafficmcp; agent not started")
	case agent == "claude":
		err = runClaude(dir, text, proxy, o, logPath, r)
	case agent == "codex":
		err = runCodex(dir, text, proxy, o, logPath, r)
	}
	r.Seconds = time.Since(agentStart).Seconds()
	if err != nil {
		r.AgentError = err.Error()
	}
	if proxy != nil {
		proxy.stop()
	}

	v, err := check(root, t, dir)
	if err != nil {
		return nil, err
	}
	r.Solved, r.TestsOK, r.ReproOK = v.Solved, v.TestsOK, v.ReproOK
	r.TestOutput = v.TestOutput
	if !v.ReproOK {
		r.ReproOutput = tail(v.ReproOut, 20)
	}
	return r, nil
}

// agentEnv is the environment of an agent run. HTTP proxies of the user are
// left alone; REPRO_PROXY tells ./repro to go through trafficmcp.
func agentEnv(dir string, proxy *trafficmcp, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		// CLAUDECODE marks a Claude Code session; a nested one would refuse to start.
		if strings.HasPrefix(kv, "CLAUDECODE=") || strings.HasPrefix(kv, "CLAUDE_CODE_ENTRYPOINT=") {
			continue
		}
		env = append(env, kv)
	}
	tmp := filepath.Join(dir, ".gotmp")
	os.MkdirAll(tmp, 0o755)
	env = append(env, "GOTMPDIR="+tmp, "GOTOOLCHAIN=local")
	if proxy != nil {
		env = append(env, "REPRO_PROXY="+proxy.proxyURL)
	} else {
		env = append(env, "REPRO_PROXY=")
	}
	return append(env, extra...)
}

func runClaude(dir, text string, proxy *trafficmcp, o runOptions, logPath string, r *result) error {
	servers := map[string]any{}
	allowed := "Bash,Read,Edit,Write,Glob,Grep"
	if proxy != nil {
		servers["trafficmcp"] = map[string]string{"type": "http", "url": proxy.apiURL + "/mcp"}
		allowed += ",mcp__trafficmcp"
	}
	config, _ := json.Marshal(map[string]any{"mcpServers": servers})
	configFile := filepath.Join(filepath.Dir(dir), filepath.Base(dir)+"-mcp.json")
	if err := os.WriteFile(configFile, config, 0o600); err != nil {
		return err
	}
	defer os.Remove(configFile)

	args := []string{"-p", text,
		"--output-format", "stream-json", "--verbose",
		"--strict-mcp-config", "--mcp-config", configFile,
		"--permission-mode", "dontAsk", "--allowedTools", allowed,
		"--setting-sources", "project,local",
		"--no-session-persistence"}
	if o.model != "" {
		args = append(args, "--model", o.model)
	}
	// CLAUDE_CODE_DISABLE_CLAUDE_MDS keeps the user's own CLAUDE.md files out.
	env := agentEnv(dir, proxy, "CLAUDE_CODE_DISABLE_CLAUDE_MDS=1")
	lines, runErr := runAgent(dir, o.timeout, env, logPath, "claude", args...)
	for _, line := range lines {
		var ev struct {
			Type    string `json:"type"`
			Message struct {
				Content []struct {
					Type string `json:"type"`
					Name string `json:"name"`
				} `json:"content"`
			} `json:"message"`
			Usage struct {
				Input         int64 `json:"input_tokens"`
				CacheCreation int64 `json:"cache_creation_input_tokens"`
				CacheRead     int64 `json:"cache_read_input_tokens"`
				Output        int64 `json:"output_tokens"`
			} `json:"usage"`
			Cost    float64 `json:"total_cost_usd"`
			Turns   int     `json:"num_turns"`
			IsError bool    `json:"is_error"`
			Result  string  `json:"result"`
			Subtype string  `json:"subtype"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "assistant":
			for _, c := range ev.Message.Content {
				if c.Type == "tool_use" {
					r.ToolCalls++
					if strings.HasPrefix(c.Name, "mcp__trafficmcp__") {
						r.ProxyCalls++
					}
				}
			}
		case "result":
			r.InputTokens = ev.Usage.Input
			r.CachedTokens = ev.Usage.CacheCreation + ev.Usage.CacheRead
			r.OutputTokens = ev.Usage.Output
			r.TotalTokens = r.InputTokens + r.CachedTokens + r.OutputTokens
			r.CostUSD, r.Turns, r.Answer = ev.Cost, ev.Turns, ev.Result
			if ev.IsError && runErr == nil {
				runErr = fmt.Errorf("claude ended with %s", ev.Subtype)
			}
		}
	}
	return runErr
}

func runCodex(dir, text string, proxy *trafficmcp, o runOptions, logPath string, r *result) error {
	args := []string{"exec", "--json", "--skip-git-repo-check", "--ephemeral", "--ignore-user-config",
		"-C", dir, "-s", o.codexSandbox}
	if o.codexSandbox == "workspace-write" {
		args = append(args, "-c", "sandbox_workspace_write.network_access=true")
		// go build writes to Go's build cache, outside the task folder.
		if cache, err := exec.Command("go", "env", "GOCACHE").Output(); err == nil {
			args = append(args, "--add-dir", strings.TrimSpace(string(cache)))
		}
	}
	if proxy != nil {
		args = append(args,
			"-c", fmt.Sprintf("mcp_servers.trafficmcp.url=%q", proxy.apiURL+"/mcp"),
			"-c", "mcp_servers.trafficmcp.tool_timeout_sec=130")
	}
	if o.model != "" {
		args = append(args, "-m", o.model)
	}
	args = append(args, text)
	lines, runErr := runAgent(dir, o.timeout, agentEnv(dir, proxy), logPath, "codex", args...)
	for _, line := range lines {
		var ev struct {
			Type string `json:"type"`
			Item struct {
				Type   string `json:"type"`
				Server string `json:"server"`
				Text   string `json:"text"`
			} `json:"item"`
			Usage struct {
				Input  int64 `json:"input_tokens"`
				Cached int64 `json:"cached_input_tokens"`
				Output int64 `json:"output_tokens"`
			} `json:"usage"`
			Message string `json:"message"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch ev.Type {
		case "item.completed":
			switch ev.Item.Type {
			case "command_execution", "file_change", "mcp_tool_call", "web_search":
				r.ToolCalls++
				if ev.Item.Type == "mcp_tool_call" && ev.Item.Server == "trafficmcp" {
					r.ProxyCalls++
				}
			case "agent_message":
				r.Answer = ev.Item.Text
			}
		case "turn.completed":
			r.Turns++
			// Codex counts cached tokens inside input_tokens.
			r.InputTokens += ev.Usage.Input - ev.Usage.Cached
			r.CachedTokens += ev.Usage.Cached
			r.OutputTokens += ev.Usage.Output
		case "turn.failed", "error":
			msg := ev.Message
			if ev.Error.Message != "" {
				msg = ev.Error.Message
			}
			if runErr == nil {
				runErr = fmt.Errorf("codex: %s", msg)
			}
		}
	}
	r.TotalTokens = r.InputTokens + r.CachedTokens + r.OutputTokens
	return runErr
}

// runAgent runs an agent, saves its JSON lines to logPath and returns them.
func runAgent(dir string, timeout time.Duration, env []string, logPath, name string, args ...string) ([][]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.WaitDelay = 10 * time.Second
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	defer logFile.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var lines [][]byte
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 1<<20), 64<<20)
	for scanner.Scan() {
		line := append([]byte(nil), scanner.Bytes()...)
		logFile.Write(append(line, '\n'))
		lines = append(lines, line)
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return lines, fmt.Errorf("stopped after the %s time limit", timeout)
	}
	if err != nil {
		return lines, fmt.Errorf("%s: %v: %s", name, err, tail(stderr.String(), 5))
	}
	return lines, nil
}

// trafficmcp is a running trafficmcp started for one agent run.
type trafficmcp struct {
	cmd      *exec.Cmd
	log      *os.File
	proxyURL string
	apiURL   string
}

func startTrafficmcp(program, logPath string) (*trafficmcp, error) {
	return startTrafficmcpArgs(program, logPath)
}

func startTrafficmcpArgs(program, logPath string, extra ...string) (*trafficmcp, error) {
	proxyPort, apiPort := freePort(), freePort()
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(program, append([]string{"start",
		"-listen", fmt.Sprintf("127.0.0.1:%d", proxyPort),
		"-api", fmt.Sprintf("127.0.0.1:%d", apiPort)}, extra...)...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		logFile.Close()
		return nil, err
	}
	p := &trafficmcp{cmd: cmd, log: logFile,
		proxyURL: fmt.Sprintf("http://127.0.0.1:%d", proxyPort),
		apiURL:   fmt.Sprintf("http://127.0.0.1:%d", apiPort)}
	client := &http.Client{Timeout: time.Second}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		resp, err := client.Get(p.apiURL + "/api/sessions")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return p, nil
			}
		}
	}
	p.stop()
	return nil, errors.New("trafficmcp did not start; see " + logPath)
}

// captured says how many requests trafficmcp holds, for dry runs.
func (p *trafficmcp) captured() string {
	if p == nil {
		return "nothing (plain mode)"
	}
	resp, err := http.Get(p.apiURL + "/api/sessions")
	if err != nil {
		return "? requests (" + err.Error() + ")"
	}
	defer resp.Body.Close()
	var page struct {
		Total int `json:"total"`
	}
	json.NewDecoder(resp.Body).Decode(&page)
	return fmt.Sprintf("%d requests", page.Total)
}

// stop ends trafficmcp. Windows has no gentle way to stop another console
// program, so it is killed, and its body folder (trafficmcp-<pid> in the temp
// folder, which a normal exit removes) is removed here.
func (p *trafficmcp) stop() {
	if p.cmd.Process != nil && p.cmd.ProcessState == nil {
		pid := p.cmd.Process.Pid
		p.cmd.Process.Kill()
		p.cmd.Wait()
		os.RemoveAll(filepath.Join(os.TempDir(), fmt.Sprintf("trafficmcp-%d", pid)))
	}
	p.log.Close()
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func splitChoice(value string, choices ...string) ([]string, error) {
	if value == "both" {
		return choices, nil
	}
	if !contains(choices, value) {
		return nil, fmt.Errorf("%q is not one of %s or both", value, strings.Join(choices, ", "))
	}
	return []string{value}, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func appendResult(dir string, r *result) error {
	f, err := os.OpenFile(filepath.Join(dir, "results.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	data, _ := json.Marshal(r)
	_, err = f.Write(append(data, '\n'))
	return errors.Join(err, f.Close())
}

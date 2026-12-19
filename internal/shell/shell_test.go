package shell

import (
	"os/exec"
	"strings"
	"testing"
)

var vars = []Var{
	{"HTTP_PROXY", "http://127.0.0.1:8888"},
	{"CA", `C:\Users\Ann O'Neil\ca.pem`},
}

func TestSet(t *testing.T) {
	tests := map[string]string{
		"bash": `# To use this: eval "$(trafficmcp env)"
export HTTP_PROXY=http://127.0.0.1:8888
export CA='C:\Users\Ann O'\''Neil\ca.pem'
`,
		"zsh": `# To use this: eval "$(trafficmcp env)"
export HTTP_PROXY=http://127.0.0.1:8888
export CA='C:\Users\Ann O'\''Neil\ca.pem'
`,
		"fish": `# To use this: trafficmcp env | source
set -gx HTTP_PROXY 'http://127.0.0.1:8888'
set -gx CA 'C:\\Users\\Ann O\'Neil\\ca.pem'
`,
		"powershell": `# To use this: trafficmcp env | Invoke-Expression
$env:HTTP_PROXY = 'http://127.0.0.1:8888'
$env:CA = 'C:\Users\Ann O''Neil\ca.pem'
`,
		"cmd": `rem To use this: run trafficmcp env, then copy its lines and paste them
set "HTTP_PROXY=http://127.0.0.1:8888"
set "CA=C:\Users\Ann O'Neil\ca.pem"
`,
	}
	for name, want := range tests {
		if got, err := Set(name, "trafficmcp env", vars); got != want || err != nil {
			t.Errorf("%s: got %v\n%s\nwant\n%s", name, err, got, want)
		}
	}
	if len(tests) != len(languages) {
		t.Errorf("tested %d of %d shells", len(tests), len(languages))
	}
}

func TestUnset(t *testing.T) {
	tests := map[string]string{
		"bash":       "unset HTTP_PROXY\nunset CA\n",
		"fish":       "set -e HTTP_PROXY\nset -e CA\n",
		"powershell": "Remove-Item Env:HTTP_PROXY -ErrorAction SilentlyContinue\nRemove-Item Env:CA -ErrorAction SilentlyContinue\n",
		"cmd":        "set \"HTTP_PROXY=\"\nset \"CA=\"\n",
	}
	for name, want := range tests {
		got, err := Unset(name, "trafficmcp env -unset", vars)
		if _, lines, _ := strings.Cut(got, "\n"); lines != want || err != nil {
			t.Errorf("%s: got %v\n%s\nwant\n%s", name, err, lines, want)
		}
	}
}

func TestUnknownShell(t *testing.T) {
	if _, err := Set("tcsh", "trafficmcp env", vars); err == nil || !strings.Contains(err.Error(), Names) {
		t.Errorf("Set = %v, want an error that lists the shells", err)
	}
}

func TestQuotePowerShell(t *testing.T) {
	if got, want := quotePowerShell(`C:\José 😀`), `'C:\Jos'+[char]233+' '+[char]55357+''+[char]56832+''`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

// The real shells have to read back exactly what we put in. The value has all
// characters that could have a meaning for one of them, and an é.
func TestRealShells(t *testing.T) {
	const value = "C:\\a b\\O'Neil\\$HOME `id` \"x\" %PATH% ;&|\\é"
	tests := []struct {
		shell   string
		program []string
		print   string
	}{
		{"bash", []string{"bash"}, `printf %s "$TEST_VALUE"`},
		{"zsh", []string{"zsh"}, `printf %s "$TEST_VALUE"`},
		{"fish", []string{"fish"}, `printf %s "$TEST_VALUE"`},
		{"powershell", []string{"powershell", "-NoProfile", "-Command"}, `[Console]::OutputEncoding = [Text.Encoding]::UTF8; [Console]::Write($env:TEST_VALUE)`},
		{"powershell", []string{"pwsh", "-NoProfile", "-Command"}, `[Console]::OutputEncoding = [Text.Encoding]::UTF8; [Console]::Write($env:TEST_VALUE)`},
	}
	for _, tt := range tests {
		t.Run(tt.program[0], func(t *testing.T) {
			if _, err := exec.LookPath(tt.program[0]); err != nil {
				t.Skip("not installed")
			}
			script, err := Set(tt.shell, "trafficmcp env", []Var{{"TEST_VALUE", value}})
			if err != nil {
				t.Fatal(err)
			}
			command := exec.Command(tt.program[0], tt.program[1:]...)
			if tt.shell == "powershell" {
				command.Args = append(command.Args, script+tt.print)
			} else {
				// The Windows bash launcher can reparse command-line quotes.
				command.Stdin = strings.NewReader(script + tt.print + "\n")
			}
			out, err := command.CombinedOutput()
			if got := strings.TrimPrefix(string(out), "\uFEFF"); got != value || err != nil {
				t.Errorf("got %q, %v\nwant %q", got, err, value)
			}
		})
	}
}

func TestDetect(t *testing.T) {
	const (
		system = `C:\Program Files\WindowsPowerShell\Modules;C:\Windows\system32\WindowsPowerShell\v1.0\Modules`
		home   = `C:\Users\ann`
	)
	tests := []struct {
		name    string
		windows bool
		env     map[string]string
		want    string
	}{
		{"cmd", true, map[string]string{"PSModulePath": system, "USERPROFILE": home}, "cmd"},
		{"PowerShell", true, map[string]string{"PSModulePath": `c:\users\ann\Documents\PowerShell\Modules;` + system, "USERPROFILE": home}, "powershell"},
		{"another user", true, map[string]string{"PSModulePath": `C:\Users\anna\Modules;` + system, "USERPROFILE": home}, "cmd"},
		{"Git Bash", true, map[string]string{"SHELL": "/usr/bin/bash", "PSModulePath": system, "USERPROFILE": home}, "bash"},
		{"Git Bash as Windows sees it", true, map[string]string{"SHELL": `C:\Program Files\Git\bin\bash.exe`, "PSModulePath": system, "USERPROFILE": home}, "bash"},
		{"macOS", false, map[string]string{"SHELL": "/bin/zsh"}, "zsh"},
		{"fish", false, map[string]string{"SHELL": "/opt/homebrew/bin/fish"}, "fish"},
		{"unknown", false, map[string]string{"SHELL": "/bin/ksh"}, "bash"},
		{"nothing", false, nil, "bash"},
	}
	for _, tt := range tests {
		if got := Detect(tt.windows, func(name string) string { return tt.env[name] }); got != tt.want {
			t.Errorf("%s: Detect = %s, want %s", tt.name, got, tt.want)
		}
	}
}

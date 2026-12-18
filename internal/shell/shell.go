// Package shell writes commands that set environment variables, in the language
// of each shell. The values are quoted, so that a path with spaces or quotes
// stays one value and cannot run anything.
package shell

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf16"
)

// Var is an environment variable.
type Var struct {
	Name, Value string
}

// language is how one shell writes things.
type language struct {
	comment string // what starts a comment
	usage   string // how to run our output, with %s for our command
	set     func(v Var) string
	unset   func(name string) string
}

// languages are all shells that we know, by name.
var languages = map[string]language{
	"bash": posix,
	"zsh":  posix,
	"fish": {
		comment: "#",
		usage:   "%s | source",
		set:     func(v Var) string { return "set -gx " + v.Name + " " + quoteFish(v.Value) },
		unset:   func(name string) string { return "set -e " + name },
	},
	"powershell": {
		comment: "#",
		usage:   "%s | Invoke-Expression",
		set:     func(v Var) string { return "$env:" + v.Name + " = " + quotePowerShell(v.Value) },
		// Windows takes HTTP_PROXY and http_proxy for the same variable, so the
		// second one is already gone. That is no error.
		unset: func(name string) string { return "Remove-Item Env:" + name + " -ErrorAction SilentlyContinue" },
	},
	"cmd": {
		comment: "rem",
		usage:   "run %s, then copy its lines and paste them",
		// The quotes are around everything. Around the value alone, they would
		// become a part of it.
		set:   func(v Var) string { return `set "` + v.Name + "=" + v.Value + `"` },
		unset: func(name string) string { return `set "` + name + `="` },
	},
}

var posix = language{
	comment: "#",
	usage:   `eval "$(%s)"`,
	set:     func(v Var) string { return "export " + v.Name + "=" + Quote(v.Value) },
	unset:   func(name string) string { return "unset " + name },
}

// Names lists the shells that Set and Unset accept.
const Names = "powershell, cmd, bash, zsh or fish"

// Usage says how to use the output of command in a shell that we know.
func Usage(shell, command string) string {
	return fmt.Sprintf(languages[shell].usage, command)
}

// Set returns the lines that set the variables. At the top is a comment that
// says how to use them, where command is the command that prints them.
//
// No line is empty, because Invoke-Expression of PowerShell refuses those.
func Set(shell, command string, vars []Var) (string, error) {
	return lines(shell, command, vars, func(l language, v Var) string { return l.set(v) })
}

// Unset returns the lines that remove the variables.
func Unset(shell, command string, vars []Var) (string, error) {
	return lines(shell, command, vars, func(l language, v Var) string { return l.unset(v.Name) })
}

func lines(shell, command string, vars []Var, write func(language, Var) string) (string, error) {
	l, ok := languages[shell]
	if !ok {
		return "", fmt.Errorf("unknown shell %q: use %s", shell, Names)
	}
	out := l.comment + " To use this: " + Usage(shell, command) + "\n"
	for _, v := range vars {
		out += write(l, v) + "\n"
	}
	return out, nil
}

var harmlessWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// Quote makes text one word for a POSIX shell. Nothing has a meaning inside
// single quotes, except for the quote that ends them.
func Quote(text string) string {
	if harmlessWord.MatchString(text) {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

func quoteFish(text string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(text) + "'"
}

// quotePowerShell writes letters such as é as numbers: 'C:\Users\Jos'+[char]233.
// Windows PowerShell reads the output of programs in an old encoding, where
// such a letter would turn into another one.
func quotePowerShell(text string) string {
	var out strings.Builder
	out.WriteString("'")
	for _, r := range text {
		switch {
		case r == '\'':
			out.WriteString("''")
		case r < 128:
			out.WriteRune(r)
		default:
			for _, unit := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&out, "'+[char]%d+'", unit)
			}
		}
	}
	out.WriteString("'")
	return out.String()
}

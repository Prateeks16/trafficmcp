package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// newCommand can also run batch files. npm, npx and many others are batch files
// on Windows (npm.cmd), which only cmd.exe can run. It splits a command line by
// rules of its own, so the usual quotes of Go would not reach the program.
func newCommand(program string, args []string) (*exec.Cmd, error) {
	extension := strings.ToLower(filepath.Ext(program))
	if extension != ".cmd" && extension != ".bat" {
		return exec.Command(program, args...), nil
	}
	line, err := batchLine(program, args)
	if err != nil {
		return nil, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	command := exec.Command(filepath.Join(system, "cmd.exe"))
	command.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	return command, nil
}

// batchLine writes the command line for cmd.exe. The switches turn off what
// could change the meaning of it: /d is for commands that run at every start,
// /v:off for "!name!". With /s, cmd.exe removes the quotes around the whole line
// and leaves all others alone.
func batchLine(program string, args []string) (string, error) {
	// Without backslashes, cmd.exe takes ./tool.cmd for a program named "." with
	// the switch /tool.cmd.
	line := `cmd.exe /d /e:on /v:off /s /c "` + quoteBatch(filepath.FromSlash(program))
	for _, arg := range args {
		if strings.ContainsAny(arg, "\r\n\x00") {
			return "", errors.New("a batch file cannot get an argument with a line break")
		}
		line += " " + quoteBatch(arg)
	}
	return line + `"`, nil
}

var plainArgument = regexp.MustCompile(`^[A-Za-z0-9#$*+\-./:?@_]+$`)

// quoteBatch puts quotes around an argument where cmd.exe needs them. Inside,
// it still replaces %name% by the value of a variable. "%cd:~,%" is a piece of a
// variable with no characters in it: put after a "%", it leaves just that "%".
func quoteBatch(arg string) string {
	if plainArgument.MatchString(arg) {
		return arg
	}
	var out strings.Builder
	backslashes := 0
	for _, r := range arg {
		switch r {
		case '\\':
			backslashes++
		case '"':
			// The program that reads this takes "" for a quote, and \" too.
			// Only "" leaves cmd.exe inside of the quotes, where & and | mean
			// nothing. Each backslash before a quote has to be there twice.
			// Go programs read "" differently: for them, it also ends the
			// quotes, so a space after it would split the argument.
			out.WriteString(strings.Repeat(`\`, backslashes) + `"`)
			backslashes = 0
		case '%':
			out.WriteString("%%cd:~,")
			backslashes = 0
		default:
			backslashes = 0
		}
		out.WriteRune(r)
	}
	return `"` + out.String() + strings.Repeat(`\`, backslashes) + `"`
}

// passOn does nothing. Windows itself tells every program in the window about
// Ctrl-C and about the end of the window.
func passOn(*os.Process, os.Signal) {}

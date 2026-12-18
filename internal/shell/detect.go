package shell

import (
	"path"
	"strings"
)

// Detect guesses the shell that we run in. windows says whether the system is
// Windows, and getenv returns environment variables.
func Detect(windows bool, getenv func(string) string) string {
	// Every POSIX system sets SHELL, and so does Git Bash on Windows. From there
	// we get it as a Windows path, like C:\Program Files\Git\bin\bash.exe.
	file := path.Base(strings.ReplaceAll(getenv("SHELL"), `\`, "/"))
	name := strings.TrimSuffix(file, ".exe")
	if _, known := languages[name]; known {
		return name
	}
	if !windows {
		return "bash" // what others print for sh, dash or ksh is the same
	}
	// PSModulePath alone says nothing: Windows sets it for all programs. But
	// PowerShell adds a folder of the user to it when it starts.
	home := strings.ToLower(getenv("USERPROFILE"))
	if home != "" && strings.Contains(strings.ToLower(getenv("PSModulePath")), home+`\`) {
		return "powershell"
	}
	return "cmd"
}

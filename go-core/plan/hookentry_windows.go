//go:build windows

package plan

import (
	"path/filepath"
	"strings"
)

// hookEntryFor returns the hook entry Claude Code runs on Windows.
//
// Why not one quoted command string: without Git Bash, Claude Code runs shell
// form through PowerShell, and PowerShell prints a command that is only a
// quoted string instead of running it — the official hooks reference lists that
// as a known failure. So the platform needs a shape PowerShell executes:
//
//   - .exe/.com (a real program): exec form. "command" is the executable alone,
//     the flag travels in "args", and onFailure=block keeps a missing or
//     failing hook from letting the tool call through.
//   - .ps1/.cmd/.bat (scripts): shell form with shell=powershell and "&" before
//     the quoted path, which is what the same reference prescribes for scripts.
//
// The split is by suffix, not by preference: exec form cannot start a script,
// and shell form cannot be trusted with a path that PowerShell would only print.
func hookEntryFor(command string) map[string]any {
	program, flag := command, ""
	if index := strings.Index(command, " --claude-plan-hook"); index >= 0 {
		program, flag = command[:index], command[index+1:]
	}
	program = strings.TrimSpace(program)
	program = strings.Trim(program, "'")
	switch strings.ToLower(filepath.Ext(program)) {
	case ".exe", ".com":
		args := []any{}
		if flag != "" {
			args = append(args, flag)
		}
		return map[string]any{"type": "command", "command": program, "args": args, "onFailure": "block", "timeout": float64(5)}
	default:
		return map[string]any{"type": "command", "command": "& '" + program + "' " + flag, "shell": "powershell", "timeout": float64(5)}
	}
}

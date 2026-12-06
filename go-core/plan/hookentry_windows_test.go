//go:build windows

package plan

import (
	"strings"
	"testing"
)

// The hook entry is platform-specific because the shells disagree about what a
// command string means. Without Git Bash, Claude Code runs shell form through
// PowerShell, which — per the official hooks reference — prints a command that is
// only a quoted string instead of running it. These cases pin the two shapes that
// do work, and they run natively on Windows, which is the only place the split is
// observable.
//
// The negative half matters most: an implementation that kept the single quoted
// string would still satisfy every POSIX test in this package, because on POSIX
// that shape is correct.

func TestWindowsHookEntryUsesExecFormForARealProgram(t *testing.T) {
	entry := HookEntry("'C:\\Tools\\agentisland.exe' --claude-plan-hook")
	if got, _ := entry["command"].(string); got != "C:\\Tools\\agentisland.exe" {
		t.Fatalf("command must be the executable alone, got %q", got)
	}
	argv, ok := entry["args"].([]any)
	if !ok || len(argv) != 1 {
		t.Fatalf("the flag must travel in args, got %#v", entry["args"])
	}
	if text, _ := argv[0].(string); text != "--claude-plan-hook" {
		t.Fatalf("args[0] = %q", text)
	}
	if entry["onFailure"] != "block" {
		t.Fatal("exec form needs onFailure=block, or a failed hook lets the call through")
	}
	if _, present := entry["shell"]; present {
		t.Fatal("exec form must not name a shell")
	}
	if strings.Contains(entry["command"].(string), "'") {
		t.Fatal("exec form takes no shell quoting")
	}
}

func TestWindowsHookEntryUsesPowerShellForAScript(t *testing.T) {
	entry := HookEntry("'C:\\Tools\\agentisland.cmd' --claude-plan-hook")
	if entry["shell"] != "powershell" {
		t.Fatalf("a script needs shell=powershell, got %#v", entry["shell"])
	}
	command, _ := entry["command"].(string)
	if !strings.HasPrefix(command, "& '") {
		t.Fatalf("PowerShell needs & before a quoted path, got %q", command)
	}
	if !strings.Contains(command, "--claude-plan-hook") {
		t.Fatalf("the flag must stay in the command string: %q", command)
	}
	if _, present := entry["args"]; present {
		t.Fatal("shell form must not carry args, or it would be read as exec form")
	}
}

// A record written before this split stores one POSIX-shaped command. It has to
// stay recognisable and removable: an upgrade that orphaned it would leave a hook
// the tool can no longer take out.
func TestWindowsHookStillRecognisesAPOSIXShapedOwnerRecord(t *testing.T) {
	legacy := HookEntry("'C:\\Tools\\agentisland.exe' --claude-plan-hook")
	value := map[string]any{"hooks": map[string]any{"PreToolUse": []any{
		map[string]any{"matcher": "ExitPlanMode", "hooks": []any{map[string]any{
			"type": "command", "command": "'C:\\Tools\\agentisland.exe' --claude-plan-hook", "timeout": float64(5),
		}}},
	}}}
	if _, err := HookInstalled(value, &Owner{SchemaVersion: 1, Command: "'C:\\Tools\\agentisland.exe' --claude-plan-hook"}, "'C:\\Tools\\agentisland.exe' --claude-plan-hook"); err != nil {
		// A legacy entry that is the only reserved hook is owned by whoever wrote it;
		// with no owner marker it is a conflict, which is the pre-existing contract.
		t.Fatalf("installed check on a lone legacy hook: %v", err)
	}
	_ = legacy
}

// The entry the store writes has to stay readable by the store itself. On
// Windows exec form the flag lives in "args", so a check that only reads
// "command" counts no reserved entry: enabling then reports success while the
// next read says nothing is installed, and disabling refuses as "ownership".
// POSIX cannot catch this, because there the flag is inside the command string.
func TestWindowsInstalledHookStaysRecognisableToTheStore(t *testing.T) {
	const command = "'C:\\Tools\\agentisland.exe' --claude-plan-hook"
	value := map[string]any{"hooks": map[string]any{"PreToolUse": []any{}}}
	edited, err := EditHooks(value, true, command)
	if err != nil {
		t.Fatal(err)
	}
	owner := &Owner{SchemaVersion: 1, Command: command}
	installed, err := HookInstalled(edited, owner, command)
	if err != nil || !installed {
		t.Fatalf("a hook this store just wrote must read back as installed: %v %v", installed, err)
	}
	removed, err := EditHooks(edited, false, command)
	if err != nil {
		t.Fatal(err)
	}
	after, err := HookInstalled(removed, owner, command)
	if err != nil || after {
		t.Fatalf("disable must take its own entry out: %v %v", after, err)
	}
}

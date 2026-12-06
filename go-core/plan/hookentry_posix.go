//go:build !windows

package plan

// hookEntryFor returns the shell form Claude Code runs through sh -c.
//
// The whole invocation is one string on purpose: on POSIX the shell tokenises
// it, so a quoted program path and its flag arrive as separate argv entries.
func hookEntryFor(command string) map[string]any {
	return map[string]any{"type": "command", "command": command, "timeout": float64(5)}
}

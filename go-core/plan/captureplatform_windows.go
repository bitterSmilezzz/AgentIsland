//go:build windows

package plan

// platformCanCapturePlan is false here: the shell that runs the hook command has
// not been established from Claude Code's Windows behaviour, so the store refuses
// to write one. See filemode_windows.go for the reasoning and GW-11 for the gap.
const platformCanCapturePlan = false

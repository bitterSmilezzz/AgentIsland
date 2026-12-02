package main

import (
	"fmt"

	"agentisland.local/desktop/internal/selftest"
)

// desktopCommand is one subcommand this binary dispatches.
//
// The table is data rather than a chain of ifs so a gate can compare what the
// entry capability matrix claims with what the binary actually does: a claim
// nobody dispatches is a lie, and a dispatch nobody documents is a capability
// nobody can find.
type desktopCommand struct {
	Name string
	// Aliases are the flag-shaped spellings of the same command.
	Aliases []string
	// NoExtraArgs keeps the historical arity: these commands answer only when
	// they are the entire command line, so anything else still reaches the
	// window's own flag parsing.
	NoExtraArgs bool
	// Internal marks plumbing that an operator never chooses (a hook a client
	// invokes). It is dispatched but is not an entry the matrix describes.
	Internal bool
	Run      func(args []string) int
}

// desktopCommands lists every subcommand this binary dispatches.
func desktopCommands() []desktopCommand {
	return []desktopCommand{
		{Name: "top", Run: runTop},
		{Name: "selftest", Aliases: []string{"--selftest"}, Run: runSelftestCommand},
		{Name: "version", Aliases: []string{"--version"}, NoExtraArgs: true, Run: runVersionCommand},
		{Name: "claude-plan-hook", Aliases: []string{"--claude-plan-hook"}, NoExtraArgs: true, Internal: true, Run: runClaudePlanHookCommand},
	}
}

// lookupDesktopCommand resolves a name or alias to its command.
func lookupDesktopCommand(name string) (desktopCommand, bool) {
	for _, command := range desktopCommands() {
		if command.Name == name {
			return command, true
		}
		for _, alias := range command.Aliases {
			if alias == name {
				return command, true
			}
		}
	}
	return desktopCommand{}, false
}

func runSelftestCommand([]string) int {
	report := selftest.Run()
	fmt.Print(report.Text())
	if report.Failed > 0 {
		return 1
	}
	return 0
}

func runVersionCommand([]string) int {
	build := "source"
	if packageVersion != "" {
		build = "packaged"
	}
	fmt.Printf("agentisland %s (%s)\n", currentVersion(), build)
	return 0
}

func runClaudePlanHookCommand([]string) int {
	return runClaudePlanHook()
}

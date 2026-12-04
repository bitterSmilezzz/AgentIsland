package gitworktree

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMain lets this test binary double as a stand-in git.
//
// A test that needs git to fail in a specific way copies this binary to git(.exe)
// and re-executes it with the marker below. That is the portable form: a shell
// script cannot serve, because the case exists to fix Windows and neither cmd.exe
// nor CreateProcess will run a #!/bin/sh file.
func TestMain(m *testing.M) {
	if realGit := os.Getenv(fakeGitEnvPrefix); realGit != "" {
		os.Exit(runFakeGit(realGit, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// runFakeGit refuses merge with the diagnostic a missing committer identity
// produces, and forwards every other subcommand to the real git.
func runFakeGit(realGit string, args []string) int {
	// The package always passes -c core.hooksPath=... first, so the subcommand is
	// not the first argument.
	remaining := args
	for len(remaining) >= 2 && remaining[0] == "-c" {
		remaining = remaining[2:]
	}
	if len(remaining) > 0 && remaining[0] == "merge" {
		fmt.Fprintln(os.Stderr, "Committer identity unknown")
		fmt.Fprintln(os.Stderr, " *** Please tell me who you are.")
		return 128
	}
	command := exec.Command(realGit, args...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode()
		}
		fmt.Fprintln(os.Stderr, strings.TrimSpace(err.Error()))
		return 1
	}
	return 0
}

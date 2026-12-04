package main

import (
	"errors"
	"os/exec"
	"runtime"
	"testing"

	"agentisland.local/core/agents"
)

// expectedOpen is written out rather than compared against systemOpen: using
// the same constant on both sides would let a changed handoff command keep the
// assertion green, which is exactly the regression this file exists to catch.
const expectedOpen = "/usr/bin/open"

// recordingOpen replaces the system handoff and records the argv this build
// would pass to LaunchServices.
func recordingOpen(t *testing.T) (*string, *[]string, func(error)) {
	t.Helper()
	command := ""
	calls := []string{}
	original := openApplication
	t.Cleanup(func() { openApplication = original })
	return &command, &calls, func(failure error) {
		openApplication = func(name string, args ...string) error {
			command = name
			calls = append(calls, args...)
			return failure
		}
	}
}

func TestLaunchSessionHandsTheExactBundleAndURLToTheSystem(t *testing.T) {
	if !handoffGate(t) {
		return
	}
	command, args, install := recordingOpen(t)
	install(nil)
	bundle, url := "com.anthropic.claudefordesktop", "codex://threads/abc"
	if err := launchSession(agents.Target{BundleID: &bundle, URL: &url}); err != nil {
		t.Fatalf("launch failed: %v", err)
	}
	// The bundle flag and the URL are the whole contract: a rewritten or
	// dropped argument would open the wrong app or the wrong thread.
	// The executable matters as much as the arguments: handing the same argv to
	// a different program would not be a LaunchServices handoff at all.
	if *command != expectedOpen {
		t.Fatalf("handoff command = %q, want %q", *command, expectedOpen)
	}
	want := []string{"-b", bundle, url}
	if len(*args) != len(want) {
		t.Fatalf("argv = %q, want %q", *args, want)
	}
	for index := range want {
		if (*args)[index] != want[index] {
			t.Fatalf("argv[%d] = %q, want %q", index, (*args)[index], want[index])
		}
	}
}

func TestLaunchSessionOmitsTheURLWhenThereIsNone(t *testing.T) {
	if !handoffGate(t) {
		return
	}
	command, args, install := recordingOpen(t)
	install(nil)
	bundle := "com.openai.codex"
	if err := launchSession(agents.Target{BundleID: &bundle}); err != nil {
		t.Fatalf("launch failed: %v", err)
	}
	// A target without an exact session must open the app, not append an empty
	// argument that /usr/bin/open would treat as a document.
	if *command != expectedOpen {
		t.Fatalf("handoff command = %q, want %q", *command, expectedOpen)
	}
	if len(*args) != 2 || (*args)[0] != "-b" || (*args)[1] != bundle {
		t.Fatalf("argv = %q", *args)
	}
}

func TestLaunchSessionRefusesTargetsWithoutABundle(t *testing.T) {
	command, args, install := recordingOpen(t)
	install(nil)
	url := "codex://threads/abc"
	err := launchSession(agents.Target{URL: &url})
	if *command != "" {
		t.Fatalf("a bundle-less target named a command: %q", *command)
	}
	if err == nil || len(*args) != 0 {
		t.Fatalf("a bundle-less target reached the system: err=%v argv=%q", err, *args)
	}
	if runtime.GOOS == "darwin" && err.Error() != "此智能体没有可打开的桌面应用" {
		t.Fatalf("unexpected refusal: %v", err)
	}
}

// The two failure shapes are separated on purpose: a non-zero exit means the
// application is missing or refused the request, while any other error is the
// handoff itself failing. Collapsing them would tell the user to install an app
// when the system call never ran.
func TestLaunchSessionDistinguishesExitFailureFromHandoffFailure(t *testing.T) {
	if !handoffGate(t) {
		return
	}
	t.Run("exit status", func(t *testing.T) {
		command, args, install := recordingOpen(t)
		install(&exec.ExitError{})
		bundle := "com.openai.codex"
		err := launchSession(agents.Target{BundleID: &bundle})
		if err == nil || err.Error() != "应用打开失败，请确认工具已安装" {
			t.Fatalf("exit failure mapped to %v", err)
		}
		if *command != expectedOpen || len(*args) != 2 {
			t.Fatalf("the handoff was not attempted through %q: %q", *command, *args)
		}
	})
	t.Run("handoff error", func(t *testing.T) {
		command, args, install := recordingOpen(t)
		install(errors.New("no such executable"))
		bundle := "com.openai.codex"
		err := launchSession(agents.Target{BundleID: &bundle})
		if err == nil || err.Error() != "无法打开智能体应用" {
			t.Fatalf("handoff failure mapped to %v", err)
		}
		if *command != expectedOpen || len(*args) != 2 {
			t.Fatalf("the handoff was not attempted through %q: %q", *command, *args)
		}
	})
}

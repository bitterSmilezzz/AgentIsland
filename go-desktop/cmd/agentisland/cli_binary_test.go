package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"agentisland.local/core/agents"
)

// executableSuffix is the extension this platform needs to run a built binary.
//
// It is not cosmetic: Windows only executes a file whose name carries the
// platform's executable extension, so a bare name builds fine and then fails
// with "executable file not found in %PATH%".
func executableSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// handoffGate is the platform contract for the session-handoff tests:
// launchSession needs /usr/bin/open, which only macOS provides. Where the handoff
// exists the caller runs its real assertions; where it does not, the documented
// refusal is asserted with errors.Is, so the test ends having proven the platform
// limit rather than skipping (--- SKIP stays 0).
func handoffGate(t *testing.T) bool {
	t.Helper()
	if sessionHandoffAvailable() {
		return true
	}
	// The platform check runs before the BundleID check, so an empty target
	// reaches it without a fixture.
	if err := launchSession(agents.Target{}); !errors.Is(err, errSessionHandoffUnsupported) {
		t.Fatalf("this platform must report %v, got %v", errSessionHandoffUnsupported, err)
	}
	return false
}

// launchdGate is the same contract for the launchctl lifecycle.
func launchdGate(t *testing.T) bool {
	t.Helper()
	if launchdAvailable() {
		return true
	}
	if err := newLaunchdLogin(t.TempDir(), "launchctl").Set(true); !errors.Is(err, errLaunchdUnsupported) {
		t.Fatalf("this platform must report %v, got %v", errLaunchdUnsupported, err)
	}
	return false
}

// TestBuiltBinaryDispatchFromAColdBuild builds this package once and then runs
// the compiled binary. The in-process selectDesktopCommand test pins the argv
// rule; it cannot pin what a user actually invokes. A command that resolves
// correctly in memory but is never reached in the shipped binary — a wrong
// ordering, a missing dispatch, a flag the window's own parser now owns — would
// still pass the unit test. This is the binary-level half of sup01.clidispatch.
func TestBuiltBinaryDispatchFromAColdBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the desktop binary")
	}
	dir := t.TempDir()
	// The suffix is not cosmetic: Windows only executes a file whose name carries
	// the platform's executable extension, so a bare name builds fine and then
	// fails with "executable file not found in %PATH%".
	binary := filepath.Join(dir, "agentisland-under-test"+executableSuffix())
	args := []string{"build", "-o", binary}
	// The nested build does not inherit this process's -overlay: that flag only
	// rewrites the files compiled now. Pass it through explicitly, or a mutation
	// checked with -overlay would never reach the binary under test.
	if overlay := os.Getenv("AGENTISLAND_TEST_OVERLAY"); overlay != "" {
		args = append(args, "-overlay", overlay)
	}
	build := exec.Command("go", append(args, ".")...)
	build.Dir = "."
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, output)
	}
	run := func(stdin string, args ...string) (string, int) {
		t.Helper()
		command := exec.Command(binary, args...)
		command.Stdin = strings.NewReader(stdin)
		combined, err := command.CombinedOutput()
		code := 0
		if err != nil {
			exit, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("run %v: %v", args, err)
			}
			code = exit.ExitCode()
		}
		return string(combined), code
	}

	// A version request reports the build it actually is. "source" is correct
	// here: the test builds without the linker stamp the packager supplies.
	output, code := run("", "version")
	if code != 0 || !strings.HasPrefix(output, "agentisland ") || !strings.Contains(output, "(source)") {
		t.Fatalf("version: code=%d output=%q", code, output)
	}
	// The flag-shaped alias must reach the same command.
	aliasOutput, aliasCode := run("", "--version")
	if aliasCode != 0 || aliasOutput != output {
		t.Fatalf("--version diverged: code=%d output=%q", aliasCode, aliasOutput)
	}
	// NoExtraArgs is behaviour, not documentation: the extra argument must not
	// be swallowed by the version command. Reaching the window parser fails on
	// the positional argument, which is the observable proof it fell through.
	if extraOutput, extraCode := run("", "version", "--json"); extraCode == 0 || !strings.Contains(extraOutput, "unexpected positional arguments") {
		t.Fatalf("version took an extra argument: code=%d output=%q", extraCode, extraOutput)
	}
	// Unknown words reach the window's own flag parsing rather than a subcommand.
	if unknownOutput, unknownCode := run("", "bogus"); unknownCode == 0 || !strings.Contains(unknownOutput, "unexpected positional arguments") {
		t.Fatalf("an unknown word was accepted: code=%d output=%q", unknownCode, unknownOutput)
	}
	// selftest is a real dispatch too, and it must actually self-check.
	if selftestOutput, selftestCode := run("", "selftest"); selftestCode != 0 || !strings.Contains(selftestOutput, "全部通过") {
		t.Fatalf("selftest: code=%d output=%q", selftestCode, selftestOutput)
	}
	if checkAvailable {
		// Use empty, isolated roots. The native process read must succeed, and
		// missing session evidence must stay unknown even if an agent is running.
		output, code := run("", "check", "--codex-home", filepath.Join(dir, "codex"), "--agent-home", dir)
		if code != 0 || !strings.Contains(output, "本次扫描未发现疑似孤儿进程") || !strings.Contains(output, "未评估持续高负载") {
			t.Fatalf("check with isolated roots: code=%d output=%q", code, output)
		}
		if output, code := run("", "check", "extra"); code != 2 || !strings.Contains(output, "用法：agentisland check") {
			t.Fatalf("check with argument: code=%d output=%q", code, output)
		}
	}
	if cleanAvailable {
		// -n must never signal. With isolated roots there is nothing to select, so
		// this also pins that an empty scan reports emptiness rather than success --
		// and that the sentence does not claim the sustained-load half was checked.
		if output, code := run("", "clean", "-n", "--codex-home", filepath.Join(dir, "codex"), "--agent-home", dir); code != 0 ||
			!strings.Contains(output, "未发现疑似孤儿进程") ||
			!strings.Contains(output, "持续高负载不在本次判据范围内") ||
			strings.Contains(output, "没有需要清理的异常") {
			t.Fatalf("clean -n with isolated roots: code=%d output=%q", code, output)
		}
	}
	// The internal hook is plumbing, not an entry: it refuses extra arguments and
	// refuses an empty payload, so it can never look like success on no input.
	if hookOutput, hookCode := run("", "claude-plan-hook", "extra"); hookCode == 0 || !strings.Contains(hookOutput, "unexpected positional arguments") {
		t.Fatalf("hook took an extra argument: code=%d output=%q", hookCode, hookOutput)
	}
	if _, hookCode := run("", "claude-plan-hook"); hookCode == 0 {
		t.Fatal("the hook accepted an empty payload")
	}
	// An empty string argument is a positional argument, not an empty argv: it
	// must be rejected by the window parser rather than resolve to a command.
	if positionalOutput, positionalCode := run("", ""); positionalCode == 0 || !strings.Contains(positionalOutput, "unexpected positional arguments") {
		t.Fatalf("an empty positional argument took a subcommand: code=%d output=%q", positionalCode, positionalOutput)
	}
	// No arguments at all reaches the window path and reports the missing store.
	if bareOutput, _ := run(""); !strings.Contains(bareOutput, "--schedule-store") {
		t.Fatalf("a bare invocation did not reach the window path: %q", bareOutput)
	}
}

//go:build unix

package managedrun

import (
	"strings"
	"testing"
	"time"
)

// startStopFixture starts a runner and waits for its ready line. The ready line
// is the synchronization point: a SIGTERM delivered before the runner installs
// its handler is the default kill action, which would make a "graceful" test
// pass for the wrong reason.
func startStopFixture(t *testing.T, name string) *ProcessLauncher {
	t.Helper()
	bin := buildTestRunner(t, name)
	launcher, err := NewProcessLauncher("runner-a", 1, bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = launcher.Stop() })
	line, err := launcher.ReadLine(5 * time.Second)
	if err != nil {
		t.Fatalf("waiting for the runner's ready line: %v", err)
	}
	if strings.TrimSpace(line) != "ready" {
		t.Fatalf("the runner started in an unexpected state: %q", line)
	}
	return launcher
}

// waitForExit polls until the launcher has reaped the child. Every stop test
// asserts the process is actually gone: an outcome that says "forced" while the
// child is still running is the failure this layer exists to prevent.
func waitForExit(t *testing.T, launcher *ProcessLauncher, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if _, done, _ := launcher.TryWait(); done {
			return
		}
		time.Sleep(pollInterval)
	}
	t.Fatal("the child did not exit within the bound")
}

// TestProcessLauncherStopGracefullyLetsAWellBehavedRunnerExit pins the first
// half of the stop order: the request is a signal, not a kill. A runner that
// honors SIGTERM must be reported as not forced, with its own exit code.
func TestProcessLauncherStopGracefullyLetsAWellBehavedRunnerExit(t *testing.T) {
	launcher := startStopFixture(t, "termonerunner")
	outcome, err := launcher.StopGracefully(3 * time.Second)
	if err != nil {
		t.Fatalf("a runner that exits on SIGTERM must not need a kill: %v", err)
	}
	if outcome.Forced {
		t.Fatal("a cooperating runner must be reported as a graceful stop")
	}
	if outcome.Code == nil || *outcome.Code != 0 {
		t.Fatalf("the runner's own exit code must be reported, got %v", outcome.Code)
	}
	waitForExit(t, launcher, 2*time.Second)
}

// TestProcessLauncherStopGracefullyEscalatesWhenTheRunnerIgnoresTerm pins the
// second half: after the grace window the stop must escalate, and the answer
// must say it did. A "graceful" receipt for a killed process would hide that
// the cooperation never came.
func TestProcessLauncherStopGracefullyEscalatesWhenTheRunnerIgnoresTerm(t *testing.T) {
	launcher := startStopFixture(t, "ignorerunner")
	started := time.Now()
	outcome, err := launcher.StopGracefully(300 * time.Millisecond)
	if err != nil {
		t.Fatalf("escalation must reap the child, got %v", err)
	}
	if !outcome.Forced {
		t.Fatal("a runner that ignored SIGTERM must be reported as forced")
	}
	if elapsed := time.Since(started); elapsed < 300*time.Millisecond {
		t.Fatalf("the grace window was skipped: %v", elapsed)
	}
	waitForExit(t, launcher, 2*time.Second)
}

// TestProcessLauncherStopGracefullyAppliesTheDefaultWhenGraceIsZero pins the
// zero-grace branch. Zero must mean "use DefaultStopGrace", not "kill at once":
// a cooperating runner still ends without being forced.
func TestProcessLauncherStopGracefullyAppliesTheDefaultWhenGraceIsZero(t *testing.T) {
	launcher := startStopFixture(t, "termonerunner")
	outcome, err := launcher.StopGracefully(0)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Forced {
		t.Fatal("zero grace must mean the default window, not an immediate kill")
	}
	waitForExit(t, launcher, 2*time.Second)
}

// TestProcessLauncherStopGracefullyAfterTheRunnerExitedIsNotForced pins the
// idempotent path: a stop on an already-finished process reports the exit it
// already had. Sending a signal to a reaped pid must not turn into an error the
// caller has to interpret.
func TestProcessLauncherStopGracefullyAfterTheRunnerExitedIsNotForced(t *testing.T) {
	bin := buildTestRunner(t, "exitonerunner")
	launcher, err := NewProcessLauncher("runner-a", 1, bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	if err := launcher.DeliverSecret("ticket"); err != nil {
		t.Fatal(err)
	}
	waitForExit(t, launcher, 5*time.Second)
	outcome, err := launcher.StopGracefully(time.Second)
	if err != nil {
		t.Fatalf("a stop after the exit must not fail: %v", err)
	}
	if outcome.Forced {
		t.Fatal("a process that already exited was not forced")
	}
	if outcome.Code == nil || *outcome.Code != 1 {
		t.Fatalf("the recorded exit code must survive, got %v", outcome.Code)
	}
}

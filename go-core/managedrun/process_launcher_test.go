package managedrun

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func buildTestRunner(t *testing.T, name string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	dir := filepath.Join(filepath.Dir(file), "testdata", name)
	out := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-o", out, ".")
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, output)
	}
	return out
}

func TestProcessLauncherEchoesTheHandshakeSecret(t *testing.T) {
	bin := buildTestRunner(t, "echorunner")
	launcher, err := NewProcessLauncher("runner-a", 1, bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	ticket, secret, err := launcher.Ticket()
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.DeliverSecret(secret); err != nil {
		t.Fatal(err)
	}
	echoed, err := launcher.ReadEcho(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := ticket.Claim(echoed, launcher.PID()); err != nil {
		t.Fatalf("claim: %v", err)
	}
	t.Cleanup(func() { _ = launcher.Stop() })
}

func TestProcessLauncherHandshakeTimeoutReclaimsTheChild(t *testing.T) {
	bin := buildTestRunner(t, "sleeprunner")
	launcher, err := NewProcessLauncher("runner-a", 1, bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	_, secret, err := launcher.Ticket()
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.DeliverSecret(secret); err != nil {
		t.Fatal(err)
	}
	_, err = launcher.ReadEcho(50 * time.Millisecond)
	if !errors.Is(err, ErrRunnerHandshakeTimeout) {
		t.Fatalf("want timeout, got %v", err)
	}
	_, done, _ := launcher.TryWait()
	if !done {
		t.Fatal("a timed-out handshake must kill the child")
	}
}

func TestLaunchRunWithARealProcessHonorsAuthorizationOrder(t *testing.T) {
	bin := buildTestRunner(t, "echorunner")
	project, target := launchFixture(t)
	launcher, err := NewProcessLauncher("runner-a", 1, bin)
	if err != nil {
		t.Fatal(err)
	}
	session, refusal := LaunchRun(project, target, RunRoleExecutor, 1, "runner-a", 1, 3*time.Second, launcher)
	if refusal != nil {
		t.Fatalf("launch must succeed: %v", refusal)
	}
	if session.Launcher == nil || session.PID() == 0 {
		t.Fatal("session must own a live process")
	}
	t.Cleanup(func() { _ = launcher.Stop() })
}

func TestProcessLauncherReadLineAfterHandshake(t *testing.T) {
	bin := buildTestRunner(t, "echorunner")
	launcher, err := NewProcessLauncher("runner-a", 1, bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	_, secret, err := launcher.Ticket()
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.DeliverSecret(secret); err != nil {
		t.Fatal(err)
	}
	if _, err := launcher.ReadEcho(time.Second); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, done, _ := launcher.TryWait()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_, done, _ := launcher.TryWait()
	if !done {
		t.Fatal("echorunner must exit after echoing")
	}
	t.Cleanup(func() { _ = launcher.Stop() })
}

func TestNewProcessLauncherRejectsAnEmptyExecutable(t *testing.T) {
	if _, err := NewProcessLauncher("runner", 1, ""); !errors.Is(err, ErrRunnerInvalidIdentity) {
		t.Fatalf("got %v", err)
	}
}
func TestStartSupervisedRunWithARealProcess(t *testing.T) {
	bin := buildTestRunner(t, "echorunner")
	project, target, lifecycle := startFixture(t)
	launcher, err := NewProcessLauncher("runner-a", 1, bin)
	if err != nil {
		t.Fatal(err)
	}
	run, refusal := StartSupervisedRun(lifecycle, project, target, RunRoleExecutor, 1, "runner-a", 1, 3*time.Second, launcher, LeasePolicy{TTLMs: 3000, RenewIntervalMs: 1000}, 1000, nil, nil)
	if refusal != nil {
		t.Fatalf("start supervised: %v", refusal)
	}
	if run.Lifecycle.Stage != Executing || run.PID() == 0 {
		t.Fatalf("want executing with a pid, got %s pid=%d", run.Lifecycle.Stage, run.PID())
	}
	t.Cleanup(func() { _ = launcher.Stop() })
}
func TestProcessLauncherTryWaitDoesNotTreatExitErrorAsTransport(t *testing.T) {
	bin := buildTestRunner(t, "echorunner")
	launcher, err := NewProcessLauncher("runner-a", 1, bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	_, secret, err := launcher.Ticket()
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.DeliverSecret(secret); err != nil {
		t.Fatal(err)
	}
	if _, err := launcher.ReadEcho(time.Second); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, done, _ := launcher.TryWait()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	code, done, err := launcher.TryWait()
	if err != nil {
		t.Fatalf("exited child must not surface wait error: %v", err)
	}
	if !done || code == nil || *code != 0 {
		t.Fatalf("want clean exit, done=%v code=%v", done, code)
	}
}

func TestProcessLauncherTryWaitReturnsNonZeroExitWithoutError(t *testing.T) {
	bin := buildTestRunner(t, "exitonerunner")
	launcher, err := NewProcessLauncher("runner-a", 1, bin)
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.Start(); err != nil {
		t.Fatal(err)
	}
	_, secret, err := launcher.Ticket()
	if err != nil {
		t.Fatal(err)
	}
	if err := launcher.DeliverSecret(secret); err != nil {
		t.Fatal(err)
	}
	if _, err := launcher.ReadEcho(time.Second); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, done, _ := launcher.TryWait()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	code, done, err := launcher.TryWait()
	if err != nil {
		t.Fatalf("non-zero exit is not transport: %v", err)
	}
	if !done || code == nil || *code != 1 {
		t.Fatalf("want exit 1, got done=%v code=%v", done, code)
	}
}

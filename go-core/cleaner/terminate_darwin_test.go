//go:build darwin

package cleaner

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"agentisland.local/core/trees"
)

// SUP-01: terminate and verify against a real process.
//
// Every other case injects a fake kill/alive pair, which proves the decision but
// not the delivery. Two properties only the real syscall path can prove:
//   - a SIGTERM the target ignores must escalate to SIGKILL;
//   - a target that exits must be reported gone, not "still running".
//
// The second one is the reason this file exists. A process that exits becomes a
// zombie until its parent collects it, and a zombie answers kill(pid, 0) with
// success. A probe built on that call therefore reports an already-dead process as
// still running -- which is exactly the receipt text a user reads as "the cleanup
// did not work".

// aliveByProbe is the naive probe the CLI used: kill(pid, 0) only.
func aliveByProbe(pid int) bool { return syscall.Kill(pid, 0) == nil }

// tableOf reads one process's state into a hit, which is how a sampler feeds the
// same question to the cleanup code.
//
// It shells out to ps because go-core must not depend on go-desktop, where the cgo
// sampler lives. The flag under test is the same one the sampler reads: a process
// whose state starts with Z has exited and is waiting to be collected.
func tableOf(t *testing.T, pid int) []trees.Hit {
	t.Helper()
	out, err := exec.Command("/bin/ps", "-o", "state=", "-p", fmt.Sprint(pid)).Output()
	if err != nil {
		return nil
	}
	state := strings.TrimSpace(string(out))
	if state == "" {
		return nil
	}
	return []trees.Hit{{PID: uint32(pid), Zombie: strings.HasPrefix(state, "Z")}}
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "target.sh")
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func startTarget(t *testing.T, body string) (*exec.Cmd, int) {
	t.Helper()
	command := exec.Command("/bin/sh", writeScript(t, body))
	if err := command.Start(); err != nil {
		t.Skipf("cannot start a synthetic child: %v", err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_, _ = command.Process.Wait()
	})
	// Let the trap be installed; sending TERM before that would make the child die
	// on the first signal and silently skip the branch under test.
	time.Sleep(250 * time.Millisecond)
	return command, command.Process.Pid
}

func TestTerminateEscalatesAgainstARealIgnoringProcess(t *testing.T) {
	_, pid := startTarget(t, "trap '' TERM\nwhile :; do sleep 0.05; done\n")

	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Fatalf("probe TERM: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	if !aliveByProbe(pid) {
		t.Fatalf("the fixture died on TERM, so the escalation is not being tested")
	}

	signals := 0
	Terminate(pid, func(target, signal int) error {
		signals++
		return syscall.Kill(target, syscall.Signal(signal))
	}, aliveByProbe, 300*time.Millisecond)

	if signals < 2 {
		t.Fatalf("Terminate sent %d signals, want TERM then KILL", signals)
	}
	// "Gone" means the process is not running, which is IsAlive's answer, not
	// kill(pid, 0)'s: after SIGKILL the process is a zombie until its parent
	// collects it, and the naive probe keeps reporting success on that zombie. Using
	// the probe here would make this case fail on the product being correct.
	gone := false
	for attempt := 0; attempt < 100; attempt++ {
		if !IsAlive(tableOf(t, pid), pid) {
			gone = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !gone {
		t.Fatalf("pid %d is still running after the escalation (table=%+v)", pid, tableOf(t, pid))
	}
	// Verify reads the outcome off a table, not off the plan.
	result := Verify([]trees.Hit{}, []KillStep{{PID: pid}}, map[int]uint64{pid: 1 << 20})
	if len(result.Confirmed) != 1 || result.Confirmed[0] != pid {
		t.Fatalf("a gone process must be confirmed: %+v", result)
	}
	if result.ReclaimedMemoryBytes != 1<<20 {
		t.Fatalf("reclaimed %d, want the recorded memory", result.ReclaimedMemoryBytes)
	}
}

func TestATargetThatExitedIsNotReportedAsStillRunning(t *testing.T) {
	// The regression this file exists for: the target exits on TERM, its parent has
	// not waited yet, so it is a zombie. kill(pid, 0) still succeeds.
	command, pid := startTarget(t, "trap 'exit 0' TERM\nwhile :; do sleep 0.05; done\n")
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Fatalf("TERM: %v", err)
	}

	// Give the shell time to act on the signal, but deliberately do NOT Wait: the
	// zombie has to still exist for this case to mean anything.
	deadline := time.Now().Add(2 * time.Second)
	zombie := false
	for time.Now().Before(deadline) {
		if table := tableOf(t, pid); len(table) == 1 && table[0].Zombie {
			zombie = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !zombie {
		// Not a failure of the product: on this machine the child was collected
		// before we looked, so the zombie branch cannot be observed here.
		t.Skip("the child was collected before its zombie state could be observed")
	}

	table := tableOf(t, pid)
	if aliveByProbe(pid) != true {
		t.Fatalf("the fixture is not a zombie after all")
	}
	if IsAlive(table, pid) {
		t.Fatalf("a zombie must count as gone, but IsAlive said alive (table=%+v)", table)
	}

	// The point of the rule: the cleanup code must not spend a grace window and a
	// SIGKILL on a process that already exited.
	signals := 0
	Terminate(pid, func(target, signal int) error {
		signals++
		return syscall.Kill(target, syscall.Signal(signal))
	}, func(target int) bool { return IsAlive(table, target) }, 300*time.Millisecond)
	if signals != 1 {
		t.Fatalf("Terminate sent %d signals to an already-exited process, want only the TERM", signals)
	}

	result := Verify(table, []KillStep{{PID: pid}}, map[int]uint64{pid: 1 << 20})
	if len(result.Confirmed) != 1 {
		t.Fatalf("a zombie must be confirmed gone: %+v", result)
	}
	_, _ = command.Process.Wait()
}

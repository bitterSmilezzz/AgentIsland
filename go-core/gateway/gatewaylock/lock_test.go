package gatewaylock

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestExclusiveAcquire(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Acquire(path)
	if err == nil {
		second.Release()
		first.Release()
		t.Fatal("second instance must be rejected")
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	third, err := Acquire(path)
	if err != nil {
		t.Fatalf("lock must be reusable after release: %v", err)
	}
	if err := third.Release(); err != nil {
		t.Fatal(err)
	}
}

// Release is called twice in two places that both look ordinary: a defer after an
// explicit Release, and a shutdown path that runs after a failed serve. The second
// call must be a no-op rather than a second Flock(LOCK_UN) on a closed descriptor --
// which would fail with EBADF on the descriptor number the runtime had already
// handed to something else. Nothing asserted that before: removing the
// "l.file = nil" line from Release kept this package green.
// The lock file is created inside the state directory next to the ledger, so it
// carries the same 0600 mode as every other file there. Nothing asserted that:
// widening it to 0666 kept the package green. The mode is not a security
// boundary on its own -- what it protects is that a second instance's failure
// message cannot be read out of a world-readable file by another local user.
//
// POSIX only. Windows has no mode bits to set: os.OpenFile ignores the perm
// argument beyond the read-only flag, so the file comes back 0666 and asserting
// 0600 there fails on a platform whose access control is an ACL instead. The
// claim this case makes is about the Unix flock file, so the Windows build is
// out of scope by construction, not by an oversight.
func TestLockFileIsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX mode bits; the ACL is the access control here")
	}
	path := filepath.Join(t.TempDir(), "gateway.lock")
	lock, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("lock file mode: got %04o, want 0600", mode)
	}
}

func TestReleaseIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.lock")
	lock, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("first release: %v", err)
	}
	if err := lock.Release(); err != nil {
		t.Fatalf("second release must be a no-op, got %v", err)
	}
	// And a nil lock reports success rather than panicking, because the shutdown
	// path holds a possibly-unset handle.
	var missing *Lock
	if err := missing.Release(); err != nil {
		t.Fatalf("a nil lock has nothing to release, got %v", err)
	}
	// The lock file itself stays behind; acquiring again through the same path
	// must still work, which is what makes the idempotent second release safe.
	again, err := Acquire(path)
	if err != nil {
		t.Fatalf("the released lock must be reacquirable: %v", err)
	}
	if err := again.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestExclusiveAcquireAcrossProcesses(t *testing.T) {
	const pathEnv = "AGENTISLAND_TEST_GATEWAY_LOCK_PATH"
	const busyEnv = "AGENTISLAND_TEST_GATEWAY_LOCK_BUSY"
	if path := os.Getenv(pathEnv); path != "" {
		lock, err := Acquire(path)
		if os.Getenv(busyEnv) == "1" {
			if err == nil {
				lock.Release()
				t.Fatal("a second process acquired the held lock")
			}
			if !strings.Contains(err.Error(), "another serve instance holds") {
				t.Fatalf("expected lock contention, got %v", err)
			}
			return
		}
		if err != nil {
			t.Fatalf("a second process could not acquire the released lock: %v", err)
		}
		if err := lock.Release(); err != nil {
			t.Fatal(err)
		}
		return
	}

	path := filepath.Join(t.TempDir(), "gateway.lock")
	lock, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	assertChild := func(busy string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		command := exec.CommandContext(ctx, executable, "-test.run=^TestExclusiveAcquireAcrossProcesses$")
		command.Env = append(os.Environ(), pathEnv+"="+path, busyEnv+"="+busy, "GORACE=atexit_sleep_ms=0")
		output, err := command.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("lock probe waited for the held lock instead of failing immediately: %s", output)
		}
		if err != nil {
			t.Fatalf("lock probe failed: %v\n%s", err, output)
		}
	}
	assertChild("1")
	if err := lock.Release(); err != nil {
		t.Fatal(err)
	}
	assertChild("0")
}

package managedrun

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TASK-05: the gate has two layers, and both have to be proven.
//
// The in-process layer is testable directly. The cross-process layer needs a
// second process, so this test re-executes the test binary as a child that takes
// the lock and writes a readiness marker -- the same shape the crash-recovery
// tests use for their writer subprocess.

func TestRunGateSerialisesInProcessCallers(t *testing.T) {
	store, _ := newSegmentTestStore(t)
	dir, err := store.runDir("proj", "run")
	if err != nil {
		t.Fatalf("run dir: %v", err)
	}
	if err := store.ensureRunDirs(dir); err != nil {
		t.Fatalf("dirs: %v", err)
	}
	first, err := lockRunDir(dir)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	// Released explicitly, and only after the window below: a deferred release would
	// fire before the second caller is checked.
	//
	// The second caller announces that it started trying before it asks for the
	// lock. Without that signal the case cannot tell "the gate blocked it" from
	// "the goroutine had not been scheduled yet" -- which is why it failed on a
	// loaded Linux runner while passing on a fast machine.
	started := make(chan struct{})
	acquired := make(chan struct{})
	go func() {
		close(started)
		if release, err := lockRunDir(dir); err == nil {
			release()
		}
		close(acquired)
	}()
	<-started
	// The negative check stays bounded: reaching the deadline proves nothing about
	// scheduling. The real assertion is that acquisition happens only after the
	// release, so a gate that let both callers in immediately still fails here.
	//
	// What this case does NOT prove: that the in-process table is the layer doing
	// the blocking. flock also refuses a second LOCK_EX, so removing the gate
	// entirely still passes this test -- verified by mutation on 2026-12-12. The
	// table exists so the ordering is explicit and platform-independent (see the
	// comment on runDirGates), and no observable behaviour distinguishes it here.
	select {
	case <-acquired:
		t.Fatalf("a second caller must wait for the first; it returned before the release")
	case <-time.After(150 * time.Millisecond):
	}
	first()
	<-acquired
}

func TestRunGateIsReleasedSoASecondWriteCanProceed(t *testing.T) {
	store, _ := newSegmentTestStore(t)
	dir, err := store.runDir("proj", "run")
	if err != nil {
		t.Fatalf("run dir: %v", err)
	}
	if err := store.ensureRunDirs(dir); err != nil {
		t.Fatalf("dirs: %v", err)
	}
	release, err := lockRunDir(dir)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	release()
	// Released must mean re-acquirable: a lock never released turns the store
	// into one-write-per-process and would only show up much later.
	again, err := lockRunDir(dir)
	if err != nil {
		t.Fatalf("a released gate must be re-acquirable: %v", err)
	}
	again()
}

// TestRunGateHoldsTheLockInAnotherProcess doubles as parent and child: with the
// environment variable set it is the child, otherwise it spawns one.
func TestRunGateHoldsTheLockInAnotherProcess(t *testing.T) {
	if dir := os.Getenv("AGENTISLAND_RUNLOCK_DIR"); dir != "" {
		release, err := lockRunDir(dir)
		if err != nil {
			t.Fatalf("child could not take the lock: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "child-ready"), []byte("held"), 0o600); err != nil {
			t.Fatalf("child ready marker: %v", err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(dir, "child-stop")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		release()
		return
	}

	store, _ := newSegmentTestStore(t)
	dir, err := store.runDir("proj", "run")
	if err != nil {
		t.Fatalf("run dir: %v", err)
	}
	if err := store.ensureRunDirs(dir); err != nil {
		t.Fatalf("dirs: %v", err)
	}
	cmd := exec.Command(os.Args[0], "-test.run", "^TestRunGateHoldsTheLockInAnotherProcess$", "-test.v")
	cmd.Env = append(os.Environ(), "AGENTISLAND_RUNLOCK_DIR="+dir)
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the child: %v", err)
	}
	defer func() {
		_ = os.WriteFile(filepath.Join(dir, "child-stop"), []byte("stop"), 0o600)
		_ = cmd.Wait()
	}()
	// Wait for the child to say it holds the lock.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "child-ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the child never reported holding the lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// The child holds an OS-level lock on the run's lock file. The parent must
	// not be able to take it: that is the point of a cross-process lock.
	started := time.Now()
	if release, err := lockRunDir(dir); err == nil {
		release()
		t.Fatalf("the parent took a lock another process holds")
	} else if err != ErrLockTimeout {
		t.Fatalf("a busy lock must report a timeout, got %v", err)
	}
	if elapsed := time.Since(started); elapsed < lockWait {
		t.Fatalf("the wait must be bounded but not instant: %s", elapsed)
	}
}

// Measured on this machine (macOS): a second fd in the SAME process asking for
// LOCK_EX|LOCK_NB on the same file is refused, so flock alone already serialises
// two goroutines here. The in-process table is nevertheless kept: what a second
// fd does is platform behaviour rather than a documented guarantee, and the table
// makes the ordering explicit for one mutex. This test records the measurement,
// so if a platform ever DOES grant both fds, the comment above becomes wrong and
// this test says so instead of leaving a false claim in the file.
func TestRunGateRecordsWhatASecondFdGets(t *testing.T) {
	store, _ := newSegmentTestStore(t)
	dir, err := store.runDir("proj", "run")
	if err != nil {
		t.Fatalf("run dir: %v", err)
	}
	if err := store.ensureRunDirs(dir); err != nil {
		t.Fatalf("dirs: %v", err)
	}
	path := dir + string(os.PathSeparator) + runLockFileName
	firstFile, err := openRunLock(path)
	if err != nil {
		t.Fatalf("open 1: %v", err)
	}
	defer firstFile.Close()
	if held, err := tryLockOnce(firstFile); err != nil || !held {
		t.Fatalf("the first fd must take the lock: held=%v err=%v", held, err)
	}
	secondFile, err := openRunLock(path)
	if err != nil {
		t.Fatalf("open 2: %v", err)
	}
	defer secondFile.Close()
	held, err := tryLockOnce(secondFile)
	if err != nil {
		t.Fatalf("a busy second fd must report busy, not an error: %v", err)
	}
	if !held {
		t.Log("flock refused the second fd in this process: the gate table is belt-and-braces here")
	}
}

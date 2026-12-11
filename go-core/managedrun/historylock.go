package managedrun

// TASK-05: the gate that makes sequence allocation safe.
//
// ADR 0045 requires writes to one run to be serialised. This file holds the
// in-process table and the acquisition order; historylock_{unix,windows}.go
// holds the OS lock.
//
// The in-process table exists because the OS lock alone cannot be relied on
// across processes AND goroutines with one mechanism: flock is per open file
// description, so two goroutines that each open the lock file get two fds. What
// happens then is platform behaviour, not a guarantee: macOS refuses the second
// LOCK_EX (so flock alone would already serialise them), while Linux's flock
// ALSO refuses it -- but only for a distinct open file description, and a future
// platform or a dup'd fd could differ. Keeping the table makes the ordering
// explicit and platform-independent, and costs one mutex.
//
// Acquisition order is always table, then file lock; release is the reverse. One
// direction everywhere is what keeps the two layers from deadlocking.

import (
	"os"
	"sync"
	"time"
)

const (
	runLockFileName = "lock"
	// lockWait bounds how long a caller waits for another process. The archive
	// uses five seconds; an unbounded wait inside a library call is a hang waiting
	// to happen, and a caller that needs longer can retry at its own level.
	lockWait = 5 * time.Second
	// lockRetry is the poll interval: the critical section is one index publish,
	// so a waiter should not add tens of milliseconds to a write of a few.
	lockRetry = 20 * time.Millisecond
)

var (
	runDirGatesMu sync.Mutex
	runDirGates   = map[string]*sync.Mutex{}
)

// lockRunDir returns a release function. The lock file is never removed: removing
// it while another process holds it open is how two processes end up locking two
// different files that share a name.
func lockRunDir(dir string) (func(), error) {
	runDirGatesMu.Lock()
	gate, found := runDirGates[dir]
	if !found {
		gate = &sync.Mutex{}
		runDirGates[dir] = gate
	}
	runDirGatesMu.Unlock()
	gate.Lock()
	unlockGate := func() { gate.Unlock() }

	file, err := openRunLock(dir + string(os.PathSeparator) + runLockFileName)
	if err != nil {
		unlockGate()
		return nil, err
	}
	deadline := time.Now().Add(lockWait)
	for {
		held, err := tryLockOnce(file)
		if err != nil {
			file.Close()
			unlockGate()
			return nil, err
		}
		if held {
			break
		}
		if time.Now().After(deadline) {
			file.Close()
			unlockGate()
			return nil, ErrLockTimeout
		}
		time.Sleep(lockRetry)
	}
	return func() {
		unlockRunLock(file)
		file.Close()
		unlockGate()
	}, nil
}

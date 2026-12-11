//go:build darwin || linux

package managedrun

// TASK-05: the cross-process half of the run gate.
//
// The in-process gate (historylock.go) makes two segmentStore values over the
// same root serialise; this file makes two PROCESSES do the same. Both are
// needed: the process gate cannot see another process, and flock cannot make two
// goroutines in one process wait on the same fd (flock is per open file
// description, so a second open in the same process would simply take it again).
//
// Ported from the archive's acquire_lock: create-or-open the lock file with
// O_NOFOLLOW and mode 0600, then retry LOCK_EX|LOCK_NB for LOCK_WAIT at LOCK_RETRY,
// so the timeout is bounded rather than an unbounded hang.

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openRunLock(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, ErrIOFailed
	}
	return os.NewFile(uintptr(fd), path), nil
}

// tryLockOnce reports (held, err). A busy lock is not an error: it is the signal
// to wait, which is why the two outcomes are separate.
func tryLockOnce(file *os.File) (bool, error) {
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if errors.Is(err, unix.EWOULDBLOCK) {
			return false, nil
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, ErrIOFailed
		}
		return true, nil
	}
}

func unlockRunLock(file *os.File) error {
	if err := unix.Flock(int(file.Fd()), unix.LOCK_UN); err != nil {
		return ErrIOFailed
	}
	return nil
}

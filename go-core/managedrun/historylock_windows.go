package managedrun

// TASK-05: the cross-process half of the run gate on Windows.
//
// Same contract as lock_unix.go: create-or-open the lock file, refuse a reparse
// point, then try an exclusive lock for lockWait at lockRetry. Windows has no
// flock, so this is LockFileEx over the first byte, which is what the archive
// used after porting the same wait loop.

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func openRunLock(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, ErrIOFailed
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, ErrIOFailed
	}
	file := os.NewFile(uintptr(handle), path)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		file.Close()
		return nil, ErrIOFailed
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		file.Close()
		// A lock file that is a reparse point could be redirected to a file the
		// store does not own, which makes the exclusion meaningless.
		return nil, ErrIOFailed
	}
	return file, nil
}

func tryLockOnce(file *os.File) (bool, error) {
	var offset windows.Overlapped
	err := windows.LockFileEx(windows.Handle(file.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	if err != nil {
		return false, ErrIOFailed
	}
	return true, nil
}

func unlockRunLock(file *os.File) error {
	var offset windows.Overlapped
	if err := windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, &offset); err != nil {
		return ErrIOFailed
	}
	return nil
}

//go:build !windows

package events

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

func openLedgerFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ELOOP) {
		return nil, errUnsafeLedgerFile
	}
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		file.Close()
		return nil, errUnsafeLedgerFile
	}
	return file, nil
}

func createLedgerTemp(dir string) (*os.File, error) {
	file, err := os.CreateTemp(dir, ".notify-ledger-*")
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		os.Remove(file.Name())
		return nil, err
	}
	return file, nil
}

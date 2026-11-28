//go:build darwin

package projectauth

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const maxPolicyLockWait = 5 * time.Second

func readPolicy(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, ErrPolicyIO
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrPolicySymlink
	}
	if !info.Mode().IsRegular() {
		return nil, ErrPolicyFileType
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, ErrPolicyPermissions
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrPolicyIO
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return nil, ErrPolicyIO
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0o077 != 0 {
		return nil, ErrPolicyPermissions
	}
	body, err := io.ReadAll(io.LimitReader(file, maxPolicyBytes+1))
	if err != nil {
		return nil, ErrPolicyIO
	}
	if len(body) > maxPolicyBytes {
		return nil, ErrPolicyCapacity
	}
	return body, nil
}

func publishPolicy(path string, body []byte) error {
	if len(body) > maxPolicyBytes {
		return ErrPolicyCapacity
	}
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return ErrPolicyIO
	}
	if info, err := os.Lstat(parent); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return ErrPolicyPermissions
	}
	temporary, err := os.CreateTemp(parent, ".policy-*.tmp")
	if err != nil {
		return ErrPolicyIO
	}
	staged := temporary.Name()
	defer os.Remove(staged)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return ErrPolicyIO
	}
	if _, err := temporary.Write(body); err != nil {
		temporary.Close()
		return ErrPolicyIO
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return ErrPolicyIO
	}
	if err := temporary.Close(); err != nil {
		return ErrPolicyIO
	}
	readBack, err := os.ReadFile(staged)
	if err != nil || !bytes.Equal(readBack, body) {
		return ErrCorrupt
	}
	if _, err := Decode(body, false); err != nil {
		return err
	}
	if existing, err := os.Lstat(path); err == nil && (existing.Mode()&os.ModeSymlink != 0 || !existing.Mode().IsRegular()) {
		return ErrPolicySymlink
	}
	if err := os.Rename(staged, path); err != nil {
		return ErrPolicyIO
	}
	if dir, err := os.Open(parent); err == nil {
		_ = dir.Sync()
		dir.Close()
	}
	return nil
}

func lockPolicy(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, ErrPolicyIO
	}
	fd, err := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, ErrPolicyIO
	}
	file := os.NewFile(uintptr(fd), path)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&0o077 != 0 {
		file.Close()
		return nil, ErrPolicyPermissions
	}
	deadline := time.Now().Add(maxPolicyLockWait)
	for {
		err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(deadline) {
			file.Close()
			return nil, ErrPolicyIO
		}
		time.Sleep(20 * time.Millisecond)
	}
}

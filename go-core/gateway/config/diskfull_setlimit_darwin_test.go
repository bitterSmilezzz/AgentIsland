//go:build darwin

package config

import "syscall"

// setFileSizeLimit caps how many bytes any file this process writes may reach.
// It can only be lowered, and exceeding it raises SIGXFSZ — which is why this
// runs in a re-exec'd child rather than inside the test process itself.
func setFileSizeLimit(limit int64) error {
	return syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: uint64(limit), Max: uint64(limit)})
}

// fileTooLargeErrText is the text a write past the cap produces here.
func fileTooLargeErrText() string {
	return syscall.EFBIG.Error()
}

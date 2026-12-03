//go:build darwin

package config

import (
	"os/signal"
	"syscall"
)

// setFileSizeLimit caps how many bytes any file this process writes may reach.
// It can only be lowered, and exceeding it raises SIGXFSZ — which is why this
// runs in a re-exec'd child rather than inside the test process itself.
func setFileSizeLimit(limit int64) error {
	return syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: uint64(limit), Max: uint64(limit)})
}

// ignoreFileSizeSignal turns the over-limit signal into a plain write error.
// Without it the default action terminates the process, and the child would die
// before reporting anything for the parent to assert on.
func ignoreFileSizeSignal() {
	signal.Ignore(syscall.SIGXFSZ)
}

// fileTooLargeErrText is the text a write past the cap produces here.
func fileTooLargeErrText() string {
	return syscall.EFBIG.Error()
}

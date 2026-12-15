// Package runtimelog is the opt-in file logger for the resident GUI. Headless
// startup never opens a log. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/runtime_log.rs.
//
// No destination until the GUI startup boundary is crossed. The destination
// cannot be restored or changed by a probe returning or by a worker outliving
// its caller: the first EnableGUI wins.
package runtimelog

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// LogCapBytes is the size cap: a log above it is emptied before the next line.
const LogCapBytes uint64 = 2 * 1024 * 1024

// Logger writes diagnostic lines to one destination, once enabled.
type Logger struct {
	mu          sync.Mutex
	destination string
}

// New returns a logger with no destination (writes are no-ops).
func New() *Logger { return &Logger{} }

// EnableGUIIn enables logging to directory. isolated uses a per-pid file name
// (agentisland-test-<pid>.log) instead of the user's log. Only the first call
// takes effect; later calls are ignored.
func (l *Logger) EnableGUIIn(directory string, isolated bool, pid int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.destination != "" {
		return
	}
	name := "agentisland-tauri.log"
	if isolated {
		name = fmt.Sprintf("agentisland-test-%d.log", pid)
	}
	l.destination = filepath.Join(directory, name)
}

// Destination returns the enabled log path (empty when not enabled).
func (l *Logger) Destination() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.destination
}

// TruncateLogIfOversized empties path when it exceeds LogCapBytes and returns
// the previous size; nil when it was under the cap or missing.
func TruncateLogIfOversized(path string) *uint64 {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	size := uint64(info.Size())
	if size <= LogCapBytes {
		return nil
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		return nil
	}
	return &size
}

// Write appends one line to the destination. With no destination it does
// nothing — not even a metadata check, truncation, file creation or stderr line.
func (l *Logger) Write(message string) {
	path := l.Destination()
	if path == "" {
		return
	}
	if before := TruncateLogIfOversized(path); before != nil {
		line := fmt.Sprintf("[run] 上一份日志 %d 字节，已按 %d 字节封顶清空", *before, LogCapBytes)
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString(line + "\n")
			_ = f.Close()
		}
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		_, _ = f.WriteString(message + "\n")
		_ = f.Close()
		return
	}
	// Fall back to stderr: the message is not silently lost.
	fmt.Fprintf(os.Stderr, "[log] 写不进 %s\n", path)
	fmt.Fprintf(os.Stderr, "[log] %s\n", message)
}

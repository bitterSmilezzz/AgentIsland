package plan

import (
	"os"
	"syscall"
)

func deviceOf(info os.FileInfo, _ string) uint64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Dev)
	}
	return 0
}

func inodeOf(info os.FileInfo, _ string) uint64 {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(stat.Ino)
	}
	return 0
}

// createdAt returns the file's birth time. Modification time cannot serve as
// identity here: an append is exactly what the hook precedes, so a body ingested
// before the transcript grew would stop matching once the event was written.
func createdAt(info os.FileInfo, _ string) (int64, uint32) {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return stat.Birthtimespec.Sec, uint32(stat.Birthtimespec.Nsec)
	}
	return 0, 0
}

// SourceIdentityAvailable reports whether this platform can read the device
// and inode a capture source identity needs. Product and test both read it, so
// a platform that later gains the fields makes the real flow run instead of
// leaving the test on the refused branch.
func SourceIdentityAvailable() bool { return true }

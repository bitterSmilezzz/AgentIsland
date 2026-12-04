package plan

import (
	"os"
	"syscall"
)

// All fields come from one stat of the same entry.
func platformIdentity(info os.FileInfo, path string) (fileIdentity, bool) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileIdentity{}, false
	}
	// createdAt is the file's birth time. Modification time cannot serve as
	// identity here: an append is exactly what the hook precedes, so a body ingested
	// before the transcript grew would stop matching once the event was written.
	return fileIdentity{
		device:      uint64(stat.Dev),
		inode:       uint64(stat.Ino),
		createdSec:  stat.Birthtimespec.Sec,
		createdNsec: uint32(stat.Birthtimespec.Nsec),
	}, true
}

// SourceIdentityAvailable reports whether this build can read the device and
// inode a capture source identity needs.
func SourceIdentityAvailable() bool { return true }

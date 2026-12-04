//go:build !darwin && !linux && !windows

package plan

import "os"

// This branch covers the platforms where this build cannot read a file identity.
// Linux and Windows are no longer among them: Linux reads device and inode from
// stat, Windows reads the volume serial number and file index through a handle
// (see identity_linux.go and identity_windows.go). Here nothing can be read, so
// resolveSource refuses the identity and the capture receiver stays unavailable.
// Fail closed: an unverifiable file must not be treated as the same file as a
// later replacement at the same path.
//
// To make one of these platforms real, supply device/inode from its stat
// structure and a birth time (the one field an append does not move), then run
// go test -race ./plan/ on that machine. Cross-compiling is not enough.
func platformIdentity(os.FileInfo, string) (fileIdentity, bool) {
	return fileIdentity{}, false
}

// SourceIdentityAvailable reports whether this build can read the device and
// inode a capture source identity needs. False here; Linux and Windows answer
// true from their own files.
func SourceIdentityAvailable() bool { return false }

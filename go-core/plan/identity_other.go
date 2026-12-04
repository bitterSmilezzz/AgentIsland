//go:build !darwin

package plan

import "os"

// This file is the not-yet-implemented branch. Linux does expose device and
// inode through stat, so the zeros here are a gap in this build, not a
// platform limitation: identityOfInfo reports them, resolveSource refuses the
// identity (see fileIdentity.verifiable), and the capture receiver therefore
// stays unavailable on these hosts. Fail closed: an unverifiable file must not
// be treated as the same file as a later replacement at the same path.
//
// To make the branch real, supply device/inode from the platform stat structure
// and a birth time (the one field an append does not move), then run
// go test -race ./plan/ on that machine. Cross-compiling is not enough.
func deviceOf(info os.FileInfo) uint64 { return 0 }

func inodeOf(info os.FileInfo) uint64 { return 0 }

// createdAt reports zero until a platform implementation supplies it. Falling
// back to mtime would be wrong here: an append is exactly what moves mtime, and
// the hook is expected to ingest before the transcript grows.
func createdAt(info os.FileInfo) (int64, uint32) { return 0, 0 }

// SourceIdentityAvailable reports whether this build can read the device and
// inode a capture source identity needs. It is false here because this build
// has not implemented them yet — not because the platforms behind this file
// cannot: Linux exposes both, as the file comment above says. Implementing
// deviceOf/inodeOf/createdAt here is what flips this to true, and the product and
// the test gates read this one value so both change together.
func SourceIdentityAvailable() bool { return false }

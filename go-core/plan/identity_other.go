//go:build !darwin

package plan

import "os"

// deviceOf and inodeOf come from the stat structure of the platform that ships
// the hook collector. Other hosts cannot supply a usable physical identity, so
// identityOfInfo reports zeros and resolveSource refuses that identity outright
// (see fileIdentity.verifiable). Fail closed: an unverifiable file must not be
// treated as the same file as a later replacement at the same path.
func deviceOf(info os.FileInfo) uint64 { return 0 }

func inodeOf(info os.FileInfo) uint64 { return 0 }

// createdAt is the file birth time, the one field an append does not move. A
// platform without it reports zero and the identity is refused, rather than
// falling back to mtime — which is exactly what an append changes.
func createdAt(info os.FileInfo) (int64, uint32) { return 0, 0 }

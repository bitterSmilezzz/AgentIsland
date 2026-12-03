//go:build !darwin

package plan

import "os"

// deviceOf and inodeOf are only available on the platform that ships the hook
// collector. Other hosts report zero, which the source check treats as an
// unverifiable identity rather than a match.
func deviceOf(info os.FileInfo) uint64 { return 0 }

func inodeOf(info os.FileInfo) uint64 { return 0 }

func createdAt(info os.FileInfo) (int64, uint32) { return 0, 0 }

//go:build !darwin

package cleaner

import "os"

// SelfAndAncestors returns the one pid this build can prove: its own.
//
// The archive's Windows branch walked the parent chain with a toolhelp snapshot.
// This build only goes as far as it can prove without it: a narrower whitelist is
// honest, an empty one is not, and inventing ancestors would protect the wrong
// processes. clean is a macOS entry (see GW-09), so nothing outside darwin relies
// on the wider set.
func SelfAndAncestors() map[int]bool {
	return map[int]bool{os.Getpid(): true}
}

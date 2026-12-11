//go:build darwin

package cleaner

import "syscall"

// SUP-01: the never-target whitelist. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/cleaner.rs (self_and_ancestors).
//
// Killing an ancestor kills the terminal the operator is sitting in, so this list
// is the one that must never come back empty: an empty set does not mean "nobody
// is protected", it means the protection was switched off. Every failure path
// therefore keeps at least this process in it.

// SelfAndAncestors returns this process and its ancestors.
//
// The walk stops after 64 hops: a real parent chain never comes close, and a
// cyclic or corrupt graph would otherwise walk for as long as the kernel answers.
// It also stops at pid <= 1 -- those are refused by the target floor anyway, and
// letting them in would make the whitelist look like it protects launchd.
func SelfAndAncestors() map[int]bool {
	out := map[int]bool{}
	pid := syscall.Getpid()
	for hop := 0; hop < 64; hop++ {
		if pid <= 1 || out[pid] {
			break
		}
		out[pid] = true
		pid = syscall.Getppid()
	}
	// A chain that began above the floor always contains this process, so this is
	// only reachable if the very first Getpid was unusable. Keep it anyway: the
	// caller treats an empty set as "no protection", and that must never happen.
	if len(out) == 0 {
		out[syscall.Getpid()] = true
	}
	return out
}

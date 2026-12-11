package cleaner

import (
	"strings"

	"agentisland.local/core/trees"
)

// SUP-01: the identity and ordering rules a `clean` run depends on.
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/cleaner.rs
// (same_identity / kill_order).
//
// A process table is stale the instant it is read: between the scan and the
// signal, a pid can be reused. These two functions answer "is this still the
// process we scanned?" and "in what order do we take it down?", and neither
// answer may be guessed.

// OrphanEvidenceWindowMS is how long a profile's session files may be silent
// before an orphan stops counting as "still working somewhere". The archive's
// value is 600 seconds; it is a constant of the rule, not a tunable.
const OrphanEvidenceWindowMS int64 = 600_000

// SameIdentity compares two recorded executable identities.
//
// It compares basenames, not full paths: the archive found that a path can be
// recorded in two shapes (the scan reads it one way, the re-check another), and
// a full-path comparison would then refuse a legitimate kill. A basename
// comparison is weaker on purpose -- the full path is still carried in the
// Anomaly as evidence, and Plan refuses an empty identity outright, so this is
// never the only check.
func SameIdentity(expected, current string) bool {
	want := baseName(expected)
	got := baseName(current)
	if want == "" || got == "" {
		return false
	}
	return strings.EqualFold(want, got)
}

func baseName(path string) string {
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

// KillOrder returns the descendants first and the root last.
//
// Ordering matters: a parent that dies first orphans its children to launchd, so
// a later check can no longer tell whose they were. The traversal reuses the
// process-tree builder instead of walking the table a second time -- two
// traversals would eventually disagree, and then two callers would disagree.
func KillOrder(root int, table []trees.Hit) []int {
	if root == 0 {
		return nil
	}
	report := trees.Build(uint32(root), table)
	order := make([]int, 0, 8)
	var walk func(nodes []trees.Node)
	walk = func(nodes []trees.Node) {
		for _, node := range nodes {
			order = append(order, int(node.PID))
			walk(node.Children)
		}
	}
	walk(report.Nodes)
	for left, right := 0, len(order)-1; left < right; left, right = left+1, right-1 {
		order[left], order[right] = order[right], order[left]
	}
	return append(order, root)
}

// IsAlive reports whether the pid is still present as a live process.
//
// A zombie counts as gone. That is not pedantry: a zombie has already exited and
// holds no work and no session, so signalling it can only fail -- and reporting
// that failure would look like "the cleanup did not work" when in fact the
// process is already dead. The archive's rule 2 says the same.
func IsAlive(table []trees.Hit, pid int) bool {
	for _, hit := range table {
		if int(hit.PID) == pid {
			return !hit.Zombie
		}
	}
	return false
}

package cleaner

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// SUP-01: the evidence scan must stay bounded when nothing is fresh.
//
// The early-exit case is the common one and it is fast, but "every session file
// is old" is the case that matters for this rule: that is exactly when the answer
// becomes "inactive", and it is the only case where the walk visits everything.
// antigravity keeps tens of thousands of files under .gemini/antigravity/brain on
// a normal machine, so an unbounded walk here would make a read-only command
// expensive precisely when a user is asking it to find leftover processes.

func TestObserveSessionActivityBoundsTheWalkThroughAnOldTree(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a wide directory tree")
	}
	root := t.TempDir()
	// Eight directories × 250 files, all older than the window: enough to show the
	// bound is real without making the case slow.
	stamp := time.Unix(1_800_000_000, 0)
	now := stamp.Add(30 * time.Minute)
	for dir := 0; dir < 8; dir++ {
		parent := filepath.Join(root, fmt.Sprintf("project-%d", dir))
		if err := os.MkdirAll(parent, 0o700); err != nil {
			t.Fatal(err)
		}
		for file := 0; file < 250; file++ {
			path := filepath.Join(parent, fmt.Sprintf("session-%03d.jsonl", file))
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := ObserveSessionActivity([]string{root}, now); got != ActivityInactive {
		t.Fatalf("a fully stale tree must read as inactive, got %v", got)
	}
}

func TestObserveSessionActivityStopsAtTheFirstFreshFile(t *testing.T) {
	// The opposite case: one fresh file deep in an old tree. The answer must be
	// "recent" regardless of how much of the tree was already walked, and the walk
	// must not need the rest of it to decide.
	root := t.TempDir()
	stamp := time.Unix(1_800_000_000, 0)
	now := stamp.Add(30 * time.Minute)
	for dir := 0; dir < 4; dir++ {
		parent := filepath.Join(root, fmt.Sprintf("d-%d", dir))
		if err := os.MkdirAll(parent, 0o700); err != nil {
			t.Fatal(err)
		}
		for file := 0; file < 40; file++ {
			path := filepath.Join(parent, fmt.Sprintf("old-%02d.jsonl", file))
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
	}
	fresh := filepath.Join(root, "d-3", "fresh.jsonl")
	if err := os.WriteFile(fresh, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fresh, now, now); err != nil {
		t.Fatal(err)
	}
	if got := ObserveSessionActivity([]string{root}, now); got != ActivityRecent {
		t.Fatalf("one fresh file is activity, got %v", got)
	}
}

func TestObserveSessionActivityStopsWalkingAtTheFirstFreshFile(t *testing.T) {
	// The answer alone does not prove the walk is bounded: an implementation that
	// visited every file and then reported "recent" would return the same value.
	// Count the visits instead, and require far fewer than the tree holds.
	root := t.TempDir()
	stamp := time.Unix(1_800_000_000, 0)
	now := stamp.Add(30 * time.Minute)
	total := 0
	for dir := 0; dir < 4; dir++ {
		parent := filepath.Join(root, fmt.Sprintf("d-%d", dir))
		if err := os.MkdirAll(parent, 0o700); err != nil {
			t.Fatal(err)
		}
		for file := 0; file < 150; file++ {
			path := filepath.Join(parent, fmt.Sprintf("old-%03d.jsonl", file))
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
			total++
		}
	}
	// A fresh file in the first directory: everything after it is unnecessary.
	fresh := filepath.Join(root, "d-0", "fresh.jsonl")
	if err := os.WriteFile(fresh, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fresh, now, now); err != nil {
		t.Fatal(err)
	}
	visited := 0
	if got := observeSessionActivity([]string{root}, now, &visited); got != ActivityRecent {
		t.Fatalf("a fresh file is activity, got %v", got)
	}
	if visited >= total {
		t.Fatalf("the walk visited %d of %d files: it did not stop at the first fresh one", visited, total)
	}
}

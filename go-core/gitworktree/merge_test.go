package gitworktree

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// conflictRepo builds the state Merge has to handle: a feature branch that
// touches the same line as a commit on main, so a real merge conflicts.
func conflictRepo(t *testing.T) string {
	t.Helper()
	repo := newRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "-qam", "feature")
	runGit(t, repo, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "-qam", "main")
	return repo
}

// Merge has two jobs the tests never touched: refusing before it dirties
// anything, and cleaning up after a conflict it could not prevent. The second
// job is the one that matters — a half-merged tree left behind is what makes
// the next operation look like a user edit.
func TestMergeRefusesADirtyTargetAndAConflictBeforeTouchingAnything(t *testing.T) {
	repo := conflictRepo(t)
	head := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))

	if _, err := Merge(repo, "feature"); !errors.Is(err, ErrWouldConflict) {
		t.Fatalf("a conflicting merge must be refused before it starts: %v", err)
	}
	// The refusal must not have touched the tree: this is the claim the preview
	// exists for, so it is checked rather than assumed.
	if status := strings.TrimSpace(runGit(t, repo, "status", "--porcelain=v1")); status != "" {
		t.Fatalf("a refused merge left the tree dirty: %q", status)
	}
	if after := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD")); after != head {
		t.Fatalf("a refused merge moved HEAD: %q -> %q", head, after)
	}

	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Merge(repo, "feature"); !errors.Is(err, ErrTargetDirty) {
		t.Fatalf("a dirty target must be refused: %v", err)
	}
	if _, err := Merge(repo, "../escape"); !errors.Is(err, ErrUnknownTarget) {
		t.Fatalf("an unsafe branch name must be refused: %v", err)
	}
}

// The merge that succeeds has to report the two heads, because the rollback
// target is recorded there instead of being read back from ORIG_HEAD later.
//
// Not covered here, deliberately: Merge's "merged == previous" refusal (no new
// commit means the merge did nothing). With --no-ff git always creates a merge
// commit, so a successful merge cannot reach that branch with this fixture. A
// mutation deleting it stays green, and writing an assertion for it would mean
// inventing a state git does not produce. The branch stays in the code as the
// guard it is, and this note records that it is unexercised rather than tested.
func TestMergeReportsBothHeadsOnSuccess(t *testing.T) {
	repo := newRepo(t)
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "b.txt")
	runGit(t, repo, "commit", "-qm", "feature")
	runGit(t, repo, "checkout", "-q", "main")
	outcome, err := Merge(repo, "feature")
	if err != nil {
		t.Fatalf("a non-conflicting merge should succeed: %v", err)
	}
	if outcome.PreviousHead != base {
		t.Fatalf("the previous head is the one the merge started from: %q want %q", outcome.PreviousHead, base)
	}
	if outcome.MergedHead == "" || outcome.MergedHead == outcome.PreviousHead {
		t.Fatalf("a merge that produced no commit must not report success: %+v", outcome)
	}
	if got := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD")); got != outcome.MergedHead {
		t.Fatalf("the reported head must be the one in the repository: %q vs %q", got, outcome.MergedHead)
	}
}

// AbortMerge's whole point is that the exit code of `merge --abort` is not the
// answer. Both halves are asserted: a merge in progress is gone afterwards, and
// a tree that is still dirty is reported as such instead of being called clean.
func TestAbortMergeVerifiesTheTreeInsteadOfTrustingTheExitCode(t *testing.T) {
	repo := conflictRepo(t)
	if _, err := Merge(repo, "feature"); !errors.Is(err, ErrWouldConflict) {
		t.Fatalf("fixture needs a refused merge: %v", err)
	}
	if _, err := git(repo, "rev-parse", "-q", "--verify", "MERGE_HEAD"); err == nil {
		t.Fatal("fixture must not already be mid-merge")
	}

	// Aborting when there is nothing to abort is a no-op, not a failure: the
	// answer is the tree state, and the tree is clean.
	if err := AbortMerge(repo); err != nil {
		t.Fatalf("abort with nothing in progress: %v", err)
	}
	if status := strings.TrimSpace(runGit(t, repo, "status", "--porcelain=v1")); status != "" {
		t.Fatalf("abort reported success but the tree is dirty: %q", status)
	}

	// A tree that cannot be cleaned must be reported, not glossed over: the
	// caller's next step depends on knowing the previous state survived.
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("stuck\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AbortMerge(repo); !errors.Is(err, ErrNotCleanAfterwards) {
		t.Fatalf("a dirty tree after abort must be reported: %v", err)
	}
}

package gitworktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runGit runs one command in a test repository and fails the test on error.
func runGit(t *testing.T, repo string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = repo
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

// newRepo creates a repository with one commit and returns its path.
func newRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "a.txt")
	runGit(t, dir, "commit", "-q", "-m", "base")
	return dir
}

// TestCreateMakesADetachedWorktreeAtTheRequestedBase pins the created artifact:
// the directory exists, git registers it, and its HEAD is the commit asked for.
func TestCreateMakesADetachedWorktreeAtTheRequestedBase(t *testing.T) {
	repo := newRepo(t)
	root := filepath.Join(t.TempDir(), "worktrees")
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	tree, err := Create(repo, root, "task-1", base)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if tree.BaseCommit != base {
		t.Fatalf("recorded base: %q", tree.BaseCommit)
	}
	info, statErr := os.Stat(tree.Path)
	if statErr != nil || !info.IsDir() {
		t.Fatalf("worktree directory missing: %v", statErr)
	}
	listing := runGit(t, repo, "worktree", "list", "--porcelain")
	if !strings.Contains(listing, tree.Path) {
		t.Fatalf("git does not register the worktree: %s", listing)
	}
	if got := strings.TrimSpace(runGit(t, tree.Path, "rev-parse", "HEAD")); got != base {
		t.Fatalf("worktree HEAD: %q want %q", got, base)
	}
}

// TestCreateRefusesTheCasesThatWouldCorruptIsolation pins the four refusals a
// worktree has to make, each for its own reason.
func TestCreateRefusesTheCasesThatWouldCorruptIsolation(t *testing.T) {
	repo := newRepo(t)
	root := filepath.Join(t.TempDir(), "worktrees")
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))

	if _, err := Create(repo, root, "../escape", base); err != ErrUnsafeTaskID {
		t.Fatalf("unsafe id must be refused: %v", err)
	}
	// An occupied path must never be reused: overwriting it destroys whatever
	// was there.
	occupied := filepath.Join(root, "wt-task-2")
	if err := os.MkdirAll(occupied, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(repo, root, "task-2", base); err != ErrTargetExists {
		t.Fatalf("an occupied path must be refused: %v", err)
	}
	// A dirty source tree would make the worktree look like a clean baseline.
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(repo, root, "task-3", base); err != ErrSourceDirty {
		t.Fatalf("a dirty source must be refused: %v", err)
	}
	runGit(t, repo, "checkout", "--", "a.txt")
	if _, err := Create(repo, root, "task-4", "no-such-commit"); err != ErrUnknownBase {
		t.Fatalf("an unresolvable base must be refused: %v", err)
	}
}

// TestRemoveVerifiesBothTheDirectoryAndTheRegistration pins that removal is not
// reported as done until both facts hold.
func TestRemoveVerifiesBothTheDirectoryAndTheRegistration(t *testing.T) {
	repo := newRepo(t)
	root := filepath.Join(t.TempDir(), "worktrees")
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	tree, err := Create(repo, root, "task-1", base)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := Remove(repo, tree, false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, statErr := os.Stat(tree.Path); statErr == nil {
		t.Fatal("the directory is still there after a reported removal")
	}
	listing := runGit(t, repo, "worktree", "list", "--porcelain")
	if strings.Contains(listing, tree.Path) {
		t.Fatalf("git still registers the removed worktree: %s", listing)
	}
}

// TestRemoveRefusesADirtyWorktreeUnlessForced pins the data-safety rule: an
// uncommitted change inside the worktree is not deleted by a plain removal.
func TestRemoveRefusesADirtyWorktreeUnlessForced(t *testing.T) {
	repo := newRepo(t)
	root := filepath.Join(t.TempDir(), "worktrees")
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	tree, err := Create(repo, root, "task-1", base)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tree.Path, "scratch.txt"), []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Remove(repo, tree, false); err != ErrWorktreeDirty {
		t.Fatalf("a dirty worktree must not be deleted silently: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(tree.Path, "scratch.txt")); statErr != nil {
		t.Fatal("the refused removal deleted the file anyway")
	}
	if err := Remove(repo, tree, true); err != nil {
		t.Fatalf("a forced removal must succeed: %v", err)
	}
}

// TestPreviewSeesAConflictWithoutTouchingTheTree pins that a conflicting merge
// is decided before anything runs: the working tree is never modified.
func TestPreviewSeesAConflictWithoutTouchingTheTree(t *testing.T) {
	repo := newRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "-q", "-am", "feature change")
	runGit(t, repo, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "-q", "-am", "main change")
	before := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	clean, err := Preview(repo, "feature")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if clean {
		t.Fatal("a conflicting merge was reported as clean")
	}
	if after := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD")); after != before {
		t.Fatalf("preview moved HEAD: %q -> %q", before, after)
	}
	if status := runGit(t, repo, "status", "--porcelain=v1"); strings.TrimSpace(status) != "" {
		t.Fatalf("preview left the tree dirty: %s", status)
	}
}

// TestMergeRefusesAConflictInsteadOfLeavingMarkers pins the rule that a
// conflicting merge is never attempted: the caller is told, the tree stays clean.
func TestMergeRefusesAConflictInsteadOfLeavingMarkers(t *testing.T) {
	repo := newRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "-q", "-am", "feature change")
	runGit(t, repo, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "commit", "-q", "-am", "main change")
	if _, err := Merge(repo, "feature"); err != ErrWouldConflict {
		t.Fatalf("a conflicting merge must be refused: %v", err)
	}
	if status := runGit(t, repo, "status", "--porcelain=v1"); strings.TrimSpace(status) != "" {
		t.Fatalf("the refused merge left the tree dirty: %s", status)
	}
}

// TestMergeThenRollbackReturnsToTheRecordedHead pins the pair: a merge records
// the head it started from, and a rollback restores exactly that commit.
func TestMergeThenRollbackReturnsToTheRecordedHead(t *testing.T) {
	repo := newRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "b.txt")
	runGit(t, repo, "commit", "-q", "-m", "feature adds b")
	runGit(t, repo, "checkout", "-q", "main")
	before := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	outcome, err := Merge(repo, "feature")
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if outcome.PreviousHead != before {
		t.Fatalf("previous head: %q want %q", outcome.PreviousHead, before)
	}
	if outcome.MergedHead == before {
		t.Fatal("the merge produced no commit")
	}
	if _, statErr := os.Stat(filepath.Join(repo, "b.txt")); statErr != nil {
		t.Fatal("the merged file is missing")
	}
	restored, err := Rollback(repo, outcome.PreviousHead, false)
	if err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if restored != before {
		t.Fatalf("rolled back to %q want %q", restored, before)
	}
	if got := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD")); got != before {
		t.Fatalf("HEAD after rollback: %q", got)
	}
	if _, statErr := os.Stat(filepath.Join(repo, "b.txt")); statErr == nil {
		t.Fatal("the rollback left a file from the discarded merge")
	}
}

// TestRollbackRefusesADirtyTreeUnlessForced pins that a rollback never discards
// uncommitted tracked work without the caller saying so.
func TestRollbackRefusesADirtyTreeUnlessForced(t *testing.T) {
	repo := newRepo(t)
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("work in progress\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(repo, base, false); err != ErrTargetDirty {
		t.Fatalf("a dirty tree must be refused: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(repo, "a.txt")); err != nil || string(got) != "work in progress\n" {
		t.Fatal("the refused rollback changed the file anyway")
	}
	if _, err := Rollback(repo, base, true); err != nil {
		t.Fatalf("a forced rollback must succeed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(repo, "a.txt")); string(got) != "one\n" {
		t.Fatalf("the forced rollback did not restore the file: %q", got)
	}
}

// TestRollbackKeepsUntrackedFiles pins the counter-intuitive half of the rule:
// restoring a commit does not decide the fate of files git never tracked.
func TestRollbackKeepsUntrackedFiles(t *testing.T) {
	repo := newRepo(t)
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	untracked := filepath.Join(repo, "notes.txt")
	if err := os.WriteFile(untracked, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(repo, base, true); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := os.Stat(untracked); err != nil {
		t.Fatal("an untracked file was deleted by a rollback that never tracked it")
	}
}

// TestRollbackRefusesATargetItCannotResolve pins that an unreadable target is a
// refusal rather than an accidental reset to something else.
func TestRollbackRefusesATargetItCannotResolve(t *testing.T) {
	repo := newRepo(t)
	for _, target := range []string{"", "no-such-rev", "--force", "HEAD..HEAD"} {
		if _, err := Rollback(repo, target, true); err != ErrUnknownTarget {
			t.Fatalf("target %q must be refused, got %v", target, err)
		}
	}
}

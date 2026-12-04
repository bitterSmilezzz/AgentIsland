package gitworktree

import (
	"errors"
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
	// The fixture pins its own end-of-line policy. A Windows runner may inherit
	// core.autocrlf=true, which makes git rewrite the committed bytes on checkout:
	// the index holds "one\n", the working tree gets "one\r\n", and a rollback then
	// restores different bytes than the fixture wrote.
	runGit(t, dir, "config", "core.autocrlf", "false")
	// The fixture also pins the committer identity. runGit passes GIT_AUTHOR_*
	// and GIT_COMMITTER_* to git, but the package's own git() only inherits the
	// environment, and a CI runner has no user.name/user.email. Merge then fails
	// with "Please tell me who you are" (exit 128) instead of conflicting.
	runGit(t, dir, "config", "user.name", "fixture")
	runGit(t, dir, "config", "user.email", "fixture@invalid")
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
	// Compared by identity, not by spelling: git prints forward slashes, and on
	// Windows it prints the long form of a directory the host may name in 8.3 form.
	registered := false
	for _, line := range strings.Split(listing, "\n") {
		if strings.HasPrefix(line, "worktree ") && sameDirectory(strings.TrimSpace(strings.TrimPrefix(line, "worktree ")), tree.Path) {
			registered = true
			break
		}
	}
	if !registered {
		// tree.Path is printed too: the next Windows receipt then shows which
		// spelling git reported instead of leaving it to be re-derived.
		t.Fatalf("git does not register the worktree %q: %s", tree.Path, listing)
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
	for _, line := range strings.Split(listing, "\n") {
		if strings.HasPrefix(line, "worktree ") && sameDirectory(strings.TrimSpace(strings.TrimPrefix(line, "worktree ")), tree.Path) {
			t.Fatalf("git still registers the removed worktree %q: %s", tree.Path, listing)
		}
	}
}

// TestVerifyRemovedSeesAStaleRegistration pins the half of removal that survives
// the directory. Deleting the directory and forgetting the registration leaves the
// same path unusable for the next caller, so the check has to read git's listing
// rather than trust that the directory is gone.
func TestVerifyRemovedSeesAStaleRegistration(t *testing.T) {
	repo := newRepo(t)
	root := filepath.Join(t.TempDir(), "worktrees")
	base := strings.TrimSpace(runGit(t, repo, "rev-parse", "HEAD"))
	tree, err := Create(repo, root, "task-1", base)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// Delete the directory behind git's back: the registration remains, which is
	// the state verifyRemoved exists to refuse.
	if err := os.RemoveAll(tree.Path); err != nil {
		t.Fatal(err)
	}
	if err := verifyRemoved(repo, tree); err != ErrRemovalIncomplete {
		t.Fatalf("a stale registration was reported as removed: %v", err)
	}
	// Pruning the registration for real must then let the same check pass.
	runGit(t, repo, "worktree", "prune")
	if err := verifyRemoved(repo, tree); err != nil {
		t.Fatalf("a pruned worktree was reported as still registered: %v", err)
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

// TestMergeReportsTheCauseInsteadOfAContradictoryAbort pins the classification.
//
// git reports a conflict as exit 1 and every other failure as something bigger.
// This fixture removes the committer identity, which is how a CI runner starts:
// merge-tree still answers, `merge --no-ff` then exits 128 with "Please tell me
// who you are". Reporting that as ErrConflictAborted claims a conflict that was
// never found and hides the only line that named the cause.
func TestMergeReportsTheCauseInsteadOfAContradictoryAbort(t *testing.T) {
	repo := newRepo(t)
	runGit(t, repo, "checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(repo, "b.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "b.txt")
	runGit(t, repo, "commit", "-q", "-m", "feature adds b")
	runGit(t, repo, "checkout", "-q", "main")
	for _, key := range []string{"user.name", "user.email"} {
		runGit(t, repo, "config", "--unset", key)
	}
	// The environment must not supply what the repository no longer holds.
	// These are unset rather than set to "": an empty value makes git complain
	// about an empty ident, which is a different failure than the CI runner's
	// genuinely absent identity.
	// An empty file rather than os.DevNull: on Windows that is NUL, and git's
	// config reader is not reliable there. GIT_CONFIG_GLOBAL/SYSTEM empty the
	// global and system scopes so only the repository's own config remains.
	emptyConfig := filepath.Join(t.TempDir(), "empty-gitconfig")
	if err := os.WriteFile(emptyConfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", emptyConfig)
	t.Setenv("GIT_CONFIG_SYSTEM", emptyConfig)
	for _, key := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "EMAIL"} {
		previous, existed := os.LookupEnv(key)
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
		key, value, restore := key, previous, existed
		t.Cleanup(func() {
			if restore {
				os.Setenv(key, value)
			}
		})
	}
	_, err := Merge(repo, "feature")
	if err == nil {
		t.Fatal("a merge with no committer identity was reported as done")
	}
	if errors.Is(err, ErrConflictAborted) {
		t.Fatalf("a missing identity was reported as a conflict: %v", err)
	}
	// The refusal must also leave the repository usable. Skipping the abort on a
	// non-conflict failure is only safe if git recorded no merge state, so that
	// is checked here rather than assumed.
	if _, mergeHeadErr := git(repo, "rev-parse", "-q", "--verify", "MERGE_HEAD"); mergeHeadErr == nil {
		t.Fatal("a non-conflict failure left the repository mid-merge")
	}
	if status := runGit(t, repo, "status", "--porcelain=v1"); strings.TrimSpace(status) != "" {
		t.Fatalf("a non-conflict failure left the tree dirty: %s", status)
	}
	if !errors.Is(err, ErrGitFailed) {
		t.Fatalf("a git failure stopped being a git failure: %v", err)
	}
	if !strings.Contains(err.Error(), "Committer identity unknown") && !strings.Contains(err.Error(), "Please tell me who you are") {
		t.Fatalf("git's own diagnostic did not survive: %v", err)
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

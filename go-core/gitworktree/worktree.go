package gitworktree

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Worktree is a directory this package created. Holding it is what allows a
// later removal: the removal has to check that the thing being deleted is the
// thing that was created.
type Worktree struct {
	Path       string
	BaseCommit string
}

// git runs one command against a repository.
//
// core.hooksPath=/dev/null is deliberate: building a worktree must not fire the
// operator's hooks. A hook is a policy of the repository's own workflow, and
// isolation bookkeeping is not that workflow.
func git(repo string, args ...string) (string, error) {
	full := append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = repo
	var diagnostic strings.Builder
	cmd.Stderr = &diagnostic
	out, err := cmd.Output()
	if err != nil {
		// Keep git's own words: "failure" alone cannot tell a missing committer
		// identity from a hook, a lock or a permission problem, and the caller
		// only sees one sentinel error.
		if message := strings.TrimSpace(diagnostic.String()); message != "" {
			return "", fmt.Errorf("%w: %s", ErrGitFailed, firstLine(message))
		}
		return "", ErrGitFailed
	}
	return string(out), nil
}

// firstLine keeps the diagnostic to the one line that names the cause.
func firstLine(message string) string {
	if index := strings.IndexByte(message, '\n'); index >= 0 {
		return strings.TrimSpace(message[:index])
	}
	return message
}

// gitAllowingFailure runs a command whose non-zero exit is an answer rather than
// an error, such as merge-tree reporting a conflict.
func gitAllowingFailure(repo string, args ...string) (bool, string, error) {
	full := append([]string{"-c", "core.hooksPath=" + os.DevNull}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = repo
	var buf, diagnostic strings.Builder
	cmd.Stdout = &buf
	cmd.Stderr = &diagnostic
	err := cmd.Run()
	if err == nil {
		return true, buf.String(), nil
	}
	var exit *exec.ExitError
	if errorsAs(err, &exit) {
		// A non-zero exit is only an answer when git got far enough to decide.
		// merge and merge-tree both report a conflict as 1 and everything else
		// (no identity, a lock, a missing ref) as something bigger, so the code
		// has to travel with the answer.
		return false, buf.String(), &gitExitError{code: exit.ExitCode(), stderr: diagnostic.String()}
	}
	return false, "", ErrGitFailed
}

// clean reports whether the working tree has no uncommitted changes, untracked
// files included.
func clean(repo string) (bool, error) {
	status, err := git(repo, "status", "--porcelain=v1")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(status) == "", nil
}

// trackedChanges reports whether tracked files differ from HEAD.
//
// It is separate from clean on purpose: `reset --hard` restores tracked files
// and leaves untracked ones alone. Using "the whole tree is clean" as the check
// after a rollback would therefore never pass, and using it in reverse would
// delete files git never knew about.
func trackedChanges(repo string) (bool, error) {
	status, err := git(repo, "status", "--porcelain=v1", "--untracked-files=no")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(status) != "", nil
}

// resolveCommit turns a revision into a full commit id.
func resolveCommit(repo, rev string) (string, error) {
	if rev == "" || len(rev) > 128 || strings.HasPrefix(rev, "-") {
		return "", ErrUnknownBase
	}
	out, err := git(repo, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	if err != nil {
		return "", ErrUnknownBase
	}
	id := strings.TrimSpace(out)
	if len(id) < 7 {
		return "", ErrUnknownBase
	}
	return id, nil
}

// Create makes a detached worktree for one task under root.
//
// The order is deliberate: the cheap, irreversible checks run first, and the git
// call runs last. A failure after the call can leave a half-created directory,
// which is the most annoying state to recover from, so everything that can
// refuse is decided before it.
func Create(repo, root, taskID, base string) (Worktree, error) {
	if !TaskIDIsSafe(taskID) {
		return Worktree{}, ErrUnsafeTaskID
	}
	path := filepath.Join(root, "wt-"+taskID)
	// Lexical containment: the id is filtered above, and this still guards
	// against a caller handing in a root that itself contains "..".
	if !strings.HasPrefix(filepath.Clean(path), filepath.Clean(root)+string(filepath.Separator)) {
		return Worktree{}, ErrOutsideRoot
	}
	if _, err := os.Lstat(path); err == nil {
		return Worktree{}, ErrTargetExists
	}
	info, err := os.Stat(repo)
	if err != nil || !info.IsDir() {
		return Worktree{}, ErrGitFailed
	}
	cleanNow, err := clean(repo)
	if err != nil {
		return Worktree{}, err
	}
	if !cleanNow {
		// Uncommitted changes belong to no commit, so a worktree built now would
		// look like a clean baseline when it is not.
		return Worktree{}, ErrSourceDirty
	}
	baseCommit, err := resolveCommit(repo, base)
	if err != nil {
		return Worktree{}, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return Worktree{}, ErrGitFailed
	}
	// The worktree is checked out on purpose. A --no-checkout worktree looks like
	// a tree whose files were all deleted (the index is written, the files are
	// not), so the very first status call reports it dirty and every guarded
	// operation afterwards refuses it. It is a task workspace, not an empty shell.
	if _, err := git(repo, "worktree", "add", "--detach", path, baseCommit); err != nil {
		return Worktree{}, err
	}
	// Verify by looking: git can report success and leave no directory in some
	// failure modes, and a worktree that is not on disk is not a worktree.
	info, statErr := os.Stat(path)
	if statErr != nil || !info.IsDir() {
		return Worktree{}, ErrGitFailed
	}
	return Worktree{Path: path, BaseCommit: baseCommit}, nil
}

// Remove deletes a worktree and verifies the deletion.
//
// force only allows deleting a worktree with uncommitted changes; it does not
// waive the verification. Deletion is reported as done only when both the
// directory and git's registration are gone, because either one alone leaves a
// problem for the next caller: a stale registration makes the same path
// unusable, and a leftover directory is an unmanaged copy of the repository.
func Remove(repo string, tree Worktree, force bool) error {
	if _, err := os.Stat(tree.Path); err != nil {
		// The directory is already gone; prune the registration and verify.
		if _, pruneErr := git(repo, "worktree", "prune"); pruneErr != nil {
			return pruneErr
		}
		return verifyRemoved(repo, tree)
	}
	if !force {
		status, err := git(tree.Path, "status", "--porcelain=v1", "--untracked-files=normal")
		if err != nil {
			return err
		}
		if strings.TrimSpace(status) != "" {
			return ErrWorktreeDirty
		}
	}
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, tree.Path)
	if _, err := git(repo, args...); err != nil {
		return err
	}
	if _, err := git(repo, "worktree", "prune"); err != nil {
		return err
	}
	return verifyRemoved(repo, tree)
}

// sameDirectory reports whether a path git printed names the directory we meant.
//
// Comparing the strings is not enough: git always prints forward slashes while
// filepath.Join on Windows produces backslashes, and a Windows temp directory can
// be handed out in 8.3 short form (RUNNER~1) while git's mingw layer prints the
// long form of the same directory. Go's own EvalSymlinks resolves reparse points
// but leaves short names alone, so it cannot bridge that gap either. File identity
// can: os.SameFile compares what the filesystem reports, so both spellings of one
// directory agree. A path that no longer exists has no identity, and that is the
// only case where the basename has to be trusted — with the parent checked first,
// so a sibling of the same name cannot pass.
func sameDirectory(printed, wanted string) bool {
	printedInfo, printedErr := os.Stat(printed)
	wantedInfo, wantedErr := os.Stat(wanted)
	if printedErr == nil && wantedErr == nil {
		return os.SameFile(printedInfo, wantedInfo)
	}
	// Both must be gone for the lexical comparison to be the only evidence.
	if printedErr != nil && wantedErr != nil {
		printedParent, printedParentErr := os.Stat(filepath.Dir(printed))
		wantedParent, wantedParentErr := os.Stat(filepath.Dir(wanted))
		if printedParentErr != nil || wantedParentErr != nil {
			return filepath.ToSlash(printed) == filepath.ToSlash(wanted)
		}
		return os.SameFile(printedParent, wantedParent) && filepath.Base(printed) == filepath.Base(wanted)
	}
	return false
}

// verifyRemoved checks the two independent facts a removal has to establish.
func verifyRemoved(repo string, tree Worktree) error {
	if _, err := os.Stat(tree.Path); err == nil {
		return ErrRemovalIncomplete
	}
	listing, err := git(repo, "worktree", "list", "--porcelain")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(listing, "\n") {
		if !strings.HasPrefix(line, "worktree ") {
			continue
		}
		registered := strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
		if sameDirectory(registered, tree.Path) {
			return ErrRemovalIncomplete
		}
	}
	return nil
}

// gitExitError carries the only classification git gives a failed command: its
// exit code. Deciding anything from a bare non-zero exit would report a missing
// committer identity as a conflict.
type gitExitError struct {
	code   int
	stderr string
}

func (e *gitExitError) Error() string {
	if message := strings.TrimSpace(firstLine(e.stderr)); message != "" {
		return fmt.Sprintf("git exit %d: %s", e.code, message)
	}
	return fmt.Sprintf("git exit %d", e.code)
}

// conflicted reports the one exit code that means "git found a conflict".
func (e *gitExitError) conflicted() bool { return e.code == 1 }

// Unwrap keeps errors.Is(err, ErrGitFailed) true: a non-zero exit is a git
// failure even when the code is classified, and callers must not have to know
// that the classification type exists.
func (e *gitExitError) Unwrap() error { return ErrGitFailed }

// exitErrorOf unwraps the classification out of a git failure.
func exitErrorOf(err error) (*gitExitError, bool) {
	var target *gitExitError
	for err != nil {
		if found, ok := err.(*gitExitError); ok {
			return found, true
		}
		tunnelled, ok := err.(interface{ Unwrap() error })
		if !ok {
			return nil, false
		}
		err = tunnelled.Unwrap()
	}
	return target, false
}

// Preview reports whether merging branch into HEAD would conflict, without
// touching the working tree or the index.
//
// merge-tree writes the trial result into the object database and reports a
// conflict as exit code 1. That is a cleaner signal than merging and aborting,
// and far more reliable than parsing human-readable output.
//
// The bool means "the merge can go ahead", not "these conflict": true is the
// clean answer. Exit 1 is still an answer, so it is returned as false with a nil
// error; every other exit is a failure to ask and comes back as an error.
func Preview(repo, branch string) (bool, error) {
	if !BranchIsSafe(branch) {
		return false, ErrUnknownTarget
	}
	ok, _, err := gitAllowingFailure(repo, "merge-tree", "--write-tree", "HEAD", branch)
	if err != nil {
		// Exit 1 is the answer "these conflict"; anything else is a failure to ask.
		if exit, classified := exitErrorOf(err); classified && exit.conflicted() {
			return false, nil
		}
		return false, err
	}
	return ok, nil
}

// MergeOutcome is what a merge produced. The previous head is what a rollback
// returns to: it is recorded here rather than guessed later from ORIG_HEAD.
type MergeOutcome struct {
	PreviousHead string
	MergedHead   string
}

// Merge brings branch into the current HEAD.
//
// The target must be clean, and a conflicting merge is never attempted: preview
// decides that first. If the merge still fails, it is aborted and the abort is
// verified, because "merge --abort returned 0" is not the same fact as "the
// working tree is clean".
func Merge(repo, branch string) (MergeOutcome, error) {
	if !BranchIsSafe(branch) {
		return MergeOutcome{}, ErrUnknownTarget
	}
	if ok, err := clean(repo); err != nil {
		return MergeOutcome{}, err
	} else if !ok {
		return MergeOutcome{}, ErrTargetDirty
	}
	previous, err := git(repo, "rev-parse", "HEAD")
	if err != nil {
		return MergeOutcome{}, err
	}
	previous = strings.TrimSpace(previous)
	if previous == "" {
		return MergeOutcome{}, ErrGitFailed
	}
	wouldConflict, err := Preview(repo, branch)
	if err != nil {
		return MergeOutcome{}, err
	}
	if !wouldConflict {
		return MergeOutcome{}, ErrWouldConflict
	}
	// gitAllowingFailure answers only the exit code that means "not clean"; every
	// other exit returns an error carrying git's own diagnostic.
	ok, _, err := gitAllowingFailure(repo, "merge", "--no-ff", "--no-edit", "-m", "merge "+branch, branch)
	if err != nil {
		// Only a conflict is a tree that has to be cleaned up. Any other failure
		// leaves nothing to abort, and reporting it as a conflict would claim a
		// conflict that was never found. Measured on this fixture with
		// GIT_CONFIG_GLOBAL/SYSTEM emptied and the committer identity unset:
		// merge-tree exits 0, merge --no-ff exits 128, and afterwards
		// `git rev-parse -q --verify MERGE_HEAD` fails while `git status
		// --porcelain` and `git diff --cached` are both empty — git refuses before
		// it records merge state, so nothing is left mid-merge.
		exit, classified := exitErrorOf(err)
		if !classified || !exit.conflicted() {
			return MergeOutcome{}, err
		}
		if abortErr := AbortMerge(repo); abortErr != nil {
			return MergeOutcome{}, abortErr
		}
		return MergeOutcome{}, ErrConflictAborted
	}
	if !ok {
		return MergeOutcome{}, ErrGitFailed
	}
	merged, err := git(repo, "rev-parse", "HEAD")
	if err != nil {
		return MergeOutcome{}, err
	}
	merged = strings.TrimSpace(merged)
	if merged == previous {
		// No new commit means the merge did nothing. Reporting success would
		// claim a merge that is not there.
		return MergeOutcome{}, ErrGitFailed
	}
	return MergeOutcome{PreviousHead: previous, MergedHead: merged}, nil
}

// AbortMerge abandons a half-done merge and verifies the tree is clean.
func AbortMerge(repo string) error {
	// The exit code of --abort is not the answer. "merge --abort returned 0" and
	// "the tree is clean" are different facts, and a failed abort can leave the
	// tree clean anyway. So the exit code is recorded, then the tree is checked.
	if _, _, err := gitAllowingFailure(repo, "merge", "--abort"); err != nil {
		if _, classified := exitErrorOf(err); !classified {
			return err
		}
	}
	cleanNow, err := clean(repo)
	if err != nil {
		return err
	}
	if !cleanNow {
		return ErrNotCleanAfterwards
	}
	return nil
}

// Rollback moves HEAD to an explicit commit.
//
// The target must be given by the caller. A rollback that reads ORIG_HEAD is
// rolling back to whatever git happened to record, which is a different
// question from "the commit this operation started from".
//
// force only discards changes to tracked files: `reset --hard` does not touch
// untracked files. That is intentional, and worth stating because it is
// counter-intuitive: a file git never tracked was never part of the rollback
// target, so restoring a commit must not decide whether it lives.
func Rollback(repo, target string, force bool) (string, error) {
	if target == "" || strings.HasPrefix(target, "-") || !RefIsSafe(target) {
		return "", ErrUnknownTarget
	}
	resolved, err := resolveCommit(repo, target)
	if err != nil {
		return "", ErrUnknownTarget
	}
	if !force {
		cleanNow, cleanErr := clean(repo)
		if cleanErr != nil {
			return "", cleanErr
		}
		if !cleanNow {
			return "", ErrTargetDirty
		}
	}
	if _, err := git(repo, "reset", "--hard", resolved); err != nil {
		return "", err
	}
	current, err := git(repo, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	current = strings.TrimSpace(current)
	if current != resolved {
		return "", ErrGitFailed
	}
	changed, err := trackedChanges(repo)
	if err != nil {
		return "", err
	}
	if changed {
		return "", ErrNotCleanAfterwards
	}
	return resolved, nil
}

// errorsAs is errors.As without importing the package at every call site.
func errorsAs(err error, target **exec.ExitError) bool {
	for err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			*target = exit
			return true
		}
		tunnelled, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = tunnelled.Unwrap()
	}
	return false
}

// describe renders a worktree for a log line without exposing the repository
// path twice.
func describe(tree Worktree) string {
	return fmt.Sprintf("%s@%s", filepath.Base(tree.Path), shortID(tree.BaseCommit))
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

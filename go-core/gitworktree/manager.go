// Package gitworktree is the real Git side of parallel isolation: it decides
// whether a task may take its own worktree, and it performs the merge and the
// rollback when the console asks for one.
//
// The coordinates come from the archived Rust implementation (TASK-07):
// `worktree_guard.rs` (the pure predicates), `worktree_lifecycle.rs` (create and
// verified removal), `worktree_merge.rs` (merge, abort and rollback) and
// `git_names.rs` (one name rule instead of three). The predicates are ported
// with the same refusal codes so a caller reading either implementation sees the
// same answer for the same input.
package gitworktree

import (
	"errors"
	"sort"
)

// ErrBranchCollision means two active tasks tried to bind one branch. A shared
// branch would let one task's commits land in the other task's context.
var ErrBranchCollision = errors.New("gitworktree: branch_collision")

// ErrBaseDrifted means the target branch moved after this task started. Merging
// then would merge onto a baseline nobody reviewed.
var ErrBaseDrifted = errors.New("gitworktree: base_drifted")

// ErrWorktreeDirty means the working tree has uncommitted changes. Those belong
// to no commit, so a new worktree would look like a clean baseline when it is
// not.
var ErrWorktreeDirty = errors.New("gitworktree: worktree_dirty")

// ErrQuotaExceeded is the sentinel a QuotaRefusal unwraps to, for callers that
// only need "was it the quota" rather than the numbers.
var ErrQuotaExceeded = errors.New("gitworktree: worktree_quota_exceeded")

// QuotaRefusal reports an allocation refused because the declared ceiling is
// already reached. It carries the numbers because the operator's next question
// is always "reached by how many, and which tasks hold them" — a bare boolean
// sends them to the logs.
type QuotaRefusal struct {
	Limit  int
	Active int
	Task   string
}

func (e *QuotaRefusal) Error() string {
	return ErrQuotaExceeded.Error() + ": limit " + itoa(e.Limit) + " reached by " + itoa(e.Active) + " active claims"
}

// Unwrap lets errors.Is(err, ErrQuotaExceeded) work without losing the numbers.
func (e *QuotaRefusal) Unwrap() error { return ErrQuotaExceeded }

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	var digits [20]byte
	i := len(digits)
	for value > 0 {
		i--
		digits[i] = byte('0' + value%10)
		value /= 10
	}
	if negative {
		i--
		digits[i] = '-'
	}
	return string(digits[i:])
}

// ErrTaskNotFound means no worktree is registered for the task id.
var ErrTaskNotFound = errors.New("gitworktree: task_not_found")

// ErrUnsafeTaskID means the id cannot be used as a directory name. It becomes a
// path component, so `..` in it would walk out of the root.
var ErrUnsafeTaskID = errors.New("gitworktree: worktree_unsafe_task_id")

// ErrTargetExists means the worktree path is already occupied. Overwriting it
// would destroy whatever was there.
var ErrTargetExists = errors.New("gitworktree: worktree_target_exists")

// ErrOutsideRoot means the resolved path escaped the given root.
var ErrOutsideRoot = errors.New("gitworktree: worktree_outside_root")

// ErrSourceDirty means the source repository has uncommitted changes.
var ErrSourceDirty = errors.New("gitworktree: worktree_source_dirty")

// ErrUnknownBase means the base commit could not be resolved.
var ErrUnknownBase = errors.New("gitworktree: worktree_unknown_base")

// ErrGitFailed means a git command itself failed: environment, permissions, a
// damaged repository. It is deliberately not a "the operation was refused"
// code, because the caller fixes it differently.
var ErrGitFailed = errors.New("gitworktree: worktree_git_failed")

// ErrRemovalIncomplete means the removal was reported as done but something is
// still there: the directory, or the registration git keeps.
var ErrRemovalIncomplete = errors.New("gitworktree: worktree_removal_incomplete")

// ErrTargetDirty means the target working tree has uncommitted changes. In a
// dirty tree a conflict cannot be attributed to one side.
var ErrTargetDirty = errors.New("gitworktree: merge_target_dirty")

// ErrWouldConflict means the merge would conflict. It is decided before the
// merge runs, so the working tree is never touched.
var ErrWouldConflict = errors.New("gitworktree: merge_would_conflict")

// ErrConflictAborted means the merge hit a conflict and was aborted. The abort
// is verified independently: git can return success while conflict markers
// remain.
var ErrConflictAborted = errors.New("gitworktree: merge_conflict_aborted")

// ErrUnknownTarget means the merge or rollback target could not be resolved.
var ErrUnknownTarget = errors.New("gitworktree: merge_unknown_target")

// ErrNotCleanAfterwards means the verification after an operation found the
// tree still dirty. Reported separately from the operation itself because it
// means the cleanup did not complete, not that the request was refused.
var ErrNotCleanAfterwards = errors.New("gitworktree: merge_not_clean_afterwards")

// spec is one task's isolation claim: which branch it owns and where it
// branched from.
type spec struct {
	taskID     string
	branch     string
	baseCommit string
	modified   map[string]bool
}

// Manager holds the active isolation claims. It is a decision layer only: it
// never runs git and never touches the disk, so it can be exercised without a
// repository.
type Manager struct {
	claims map[string]*spec
	// limit is the most claims that may be alive at once. Zero means "not
	// declared", which is the behaviour every caller had before quotas
	// existed: an undeclared ceiling must not start refusing work.
	limit int
}

// NewManager returns a manager with no claims and no quota.
func NewManager() *Manager { return &Manager{claims: map[string]*spec{}} }

// NewManagerWithLimit returns a manager that refuses to keep more than limit
// claims alive at once. A non-positive limit means no quota.
//
// The quota counts live claims, not allocations: a ceiling on how many were
// ever made would fill up permanently after the first few long tasks and then
// refuse work forever. A released claim frees its slot.
func NewManagerWithLimit(limit int) *Manager {
	manager := NewManager()
	if limit > 0 {
		manager.limit = limit
	}
	return manager
}

// Limit reports the declared ceiling, 0 when none is declared.
func (m *Manager) Limit() int { return m.limit }

// Active reports how many claims are alive.
func (m *Manager) Active() int { return len(m.claims) }

// Allocate binds a task to its own branch and records the base it branched
// from.
//
// Two refusals happen here because both are cheaper to prevent than to repair:
// a dirty source tree would produce a worktree that looks like a clean baseline,
// and a branch already bound to another active task would let commits cross
// between tasks.
func (m *Manager) Allocate(taskID, branch, baseCommit string, clean bool) error {
	if !clean {
		return ErrWorktreeDirty
	}
	// The quota is checked before anything is written, so a refused allocation
	// leaves no claim behind. Re-allocating a task that already holds a claim
	// does not raise the live count, so it is not a quota violation — refusing
	// it would make a task unable to refresh its own claim once the ceiling was
	// reached by others.
	if m.limit > 0 {
		if _, existing := m.claims[taskID]; !existing && len(m.claims) >= m.limit {
			return &QuotaRefusal{Limit: m.limit, Active: len(m.claims), Task: taskID}
		}
	}
	for id, existing := range m.claims {
		if id != taskID && existing.branch == branch {
			return ErrBranchCollision
		}
	}
	m.claims[taskID] = &spec{taskID: taskID, branch: branch, baseCommit: baseCommit, modified: map[string]bool{}}
	return nil
}

// RecordPaths records the files this task changed, which is what makes overlap
// detection possible before a merge instead of after a conflict.
func (m *Manager) RecordPaths(taskID string, paths []string) error {
	claim, ok := m.claims[taskID]
	if !ok {
		return ErrTaskNotFound
	}
	for _, path := range paths {
		claim.modified[path] = true
	}
	return nil
}

// PreMergeCheck refuses a merge whose target moved since the task started.
//
// The comparison is against the commit recorded at allocation time, not against
// "whatever HEAD is now": a baseline that advanced after review means the
// review covered different code.
func (m *Manager) PreMergeCheck(taskID, currentTargetHead string) error {
	claim, ok := m.claims[taskID]
	if !ok {
		return ErrTaskNotFound
	}
	if claim.baseCommit != currentTargetHead {
		return ErrBaseDrifted
	}
	return nil
}

// PathOverlaps returns the files two active tasks both changed, sorted so the
// answer is stable. An empty list means the changes are disjoint.
func (m *Manager) PathOverlaps(taskA, taskB string) ([]string, error) {
	a, ok := m.claims[taskA]
	if !ok {
		return nil, ErrTaskNotFound
	}
	b, ok := m.claims[taskB]
	if !ok {
		return nil, ErrTaskNotFound
	}
	out := make([]string, 0, len(a.modified))
	for path := range a.modified {
		if b.modified[path] {
			out = append(out, path)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Release drops a claim. The branch becomes available to another task only
// after this, which is why releasing is a step of its own rather than a side
// effect of removing the directory.
func (m *Manager) Release(taskID string) bool {
	if _, ok := m.claims[taskID]; !ok {
		return false
	}
	delete(m.claims, taskID)
	return true
}

// Branch returns the branch a task owns and whether it is registered.
func (m *Manager) Branch(taskID string) (string, bool) {
	claim, ok := m.claims[taskID]
	if !ok {
		return "", false
	}
	return claim.branch, true
}

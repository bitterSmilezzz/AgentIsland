package gitworktree

import (
	"testing"
)

// TestNamesRefuseWhatWouldBeReadAsSomethingElse pins the name rules. Each case is
// a way a name stops being a name: an option, a path escape, a range, or a
// component git itself reserves.
func TestNamesRefuseWhatWouldBeReadAsSomethingElse(t *testing.T) {
	for _, name := range []string{"", "-x", "/lead", "trail/", "a..b", "a//b", "trail.", "HEAD", ".hidden", "x.lock", "a b", "a?b", "a#b", "任务"} {
		if BranchIsSafe(name) {
			t.Fatalf("branch %q must be refused", name)
		}
	}
	for _, name := range []string{"main", "feature/login", "task/a+b", "release-1.2", "fix_1"} {
		if !BranchIsSafe(name) {
			t.Fatalf("branch %q must be accepted", name)
		}
	}
	for _, rev := range []string{"", "-x", "a..b"} {
		if RefIsSafe(rev) {
			t.Fatalf("ref %q must be refused", rev)
		}
	}
	for _, rev := range []string{"HEAD", "HEAD~3", "origin/main", "v1.2.3^{}"} {
		if !RefIsSafe(rev) {
			t.Fatalf("ref %q must be accepted", rev)
		}
	}
}

// TestOneNameRuleAcrossBranchAndRef pins the lesson the archived implementation
// had to learn: a name accepted in one place and refused in another produces a
// caller who is refused for no visible reason. A branch name must also be
// acceptable as the ref it is pushed and summarised under.
func TestOneNameRuleAcrossBranchAndRef(t *testing.T) {
	for _, name := range []string{"feature/login", "task/a+b", "release-1.2", "fix_1"} {
		if !BranchIsSafe(name) || !RefIsSafe(name) {
			t.Fatalf("%q must be acceptable in both roles", name)
		}
	}
}

// TestTaskIDsAreNarrowerThanBranchNames pins that a task id becomes a directory
// name, so it accepts less than a branch: no slashes, no dots, no leading dot.
func TestTaskIDsAreNarrowerThanBranchNames(t *testing.T) {
	for _, id := range []string{"", ".hidden", "a/b", "a.b", "a b", "任务", "../escape"} {
		if TaskIDIsSafe(id) {
			t.Fatalf("task id %q must be refused", id)
		}
	}
	for _, id := range []string{"task-1", "task_1", "T1", "a1b2"} {
		if !TaskIDIsSafe(id) {
			t.Fatalf("task id %q must be accepted", id)
		}
	}
}

// TestTwoActiveTasksCannotShareABranch pins the isolation claim: a shared branch
// lets one task commit into another task's context.
func TestTwoActiveTasksCannotShareABranch(t *testing.T) {
	m := NewManager()
	if err := m.Allocate("task-1", "feature/login", "c-1", true); err != nil {
		t.Fatal(err)
	}
	if err := m.Allocate("task-2", "feature/login", "c-1", true); err != ErrBranchCollision {
		t.Fatalf("a shared branch must be refused: %v", err)
	}
	if err := m.Allocate("task-2", "feature/signup", "c-1", true); err != nil {
		t.Fatalf("a distinct branch must be accepted: %v", err)
	}
	// The same task may restate its own branch; that is not a collision.
	if err := m.Allocate("task-1", "feature/login", "c-1", true); err != nil {
		t.Fatalf("re-allocating the same task must be accepted: %v", err)
	}
}

// TestDirtySourceIsRefusedBeforeAnythingIsAllocated pins the dirty-tree guard.
func TestDirtySourceIsRefusedBeforeAnythingIsAllocated(t *testing.T) {
	m := NewManager()
	if err := m.Allocate("task-1", "b", "c", false); err != ErrWorktreeDirty {
		t.Fatalf("a dirty source must be refused: %v", err)
	}
	if _, ok := m.Branch("task-1"); ok {
		t.Fatal("a refused allocation left a claim behind")
	}
}

// TestBaseDriftRefusesTheMerge pins that a baseline which moved after review
// cannot be merged onto: the review covered different code.
func TestBaseDriftRefusesTheMerge(t *testing.T) {
	m := NewManager()
	if err := m.Allocate("task-1", "b-1", "c-base", true); err != nil {
		t.Fatal(err)
	}
	if err := m.PreMergeCheck("task-1", "c-base"); err != nil {
		t.Fatalf("an unmoved target must pass: %v", err)
	}
	if err := m.PreMergeCheck("task-1", "c-drifted"); err != ErrBaseDrifted {
		t.Fatalf("a drifted baseline must be refused: %v", err)
	}
	if err := m.PreMergeCheck("task-missing", "c-base"); err != ErrTaskNotFound {
		t.Fatalf("an unknown task must be refused: %v", err)
	}
}

// TestPathOverlapFindsSharedFiles pins the pre-conflict warning: two tasks that
// changed one file are a conflict waiting to happen, and the answer is sorted so
// it does not depend on map iteration order.
func TestPathOverlapFindsSharedFiles(t *testing.T) {
	m := NewManager()
	for _, id := range []string{"task-1", "task-2", "task-3"} {
		if err := m.Allocate(id, "b-"+id, "c", true); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.RecordPaths("task-1", []string{"src/auth.go", "src/models.go"}); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordPaths("task-2", []string{"src/views.go", "src/models.go", "src/auth.go"}); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordPaths("task-3", []string{"docs/README.md"}); err != nil {
		t.Fatal(err)
	}
	overlaps, err := m.PathOverlaps("task-1", "task-2")
	if err != nil {
		t.Fatal(err)
	}
	if len(overlaps) != 2 || overlaps[0] != "src/auth.go" || overlaps[1] != "src/models.go" {
		t.Fatalf("overlaps: %v", overlaps)
	}
	disjoint, err := m.PathOverlaps("task-1", "task-3")
	if err != nil {
		t.Fatal(err)
	}
	if len(disjoint) != 0 {
		t.Fatalf("orthogonal work reported an overlap: %v", disjoint)
	}
}

// TestReleaseFreesTheBranchForReuse pins that a branch becomes available only
// after the claim is released, not when the directory happens to be gone.
func TestReleaseFreesTheBranchForReuse(t *testing.T) {
	m := NewManager()
	if err := m.Allocate("task-1", "branch-a", "c", true); err != nil {
		t.Fatal(err)
	}
	if err := m.Allocate("task-2", "branch-a", "c", true); err != ErrBranchCollision {
		t.Fatalf("the branch is still claimed: %v", err)
	}
	if !m.Release("task-1") {
		t.Fatal("release reported nothing to release")
	}
	if m.Release("task-1") {
		t.Fatal("release reported success twice")
	}
	if err := m.Allocate("task-2", "branch-a", "c", true); err != nil {
		t.Fatalf("a released branch must be reusable: %v", err)
	}
}

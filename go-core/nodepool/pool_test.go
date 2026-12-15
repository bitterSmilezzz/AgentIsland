package nodepool

import "testing"

func TestRegisterHeartbeatAndSweep(t *testing.T) {
	r := New()
	r.Register("node-1", "N1", []string{"gpu"}, 4, 1000)
	n, _ := r.Node("node-1")
	if n.Status != StatusOnline || n.IdleSlots() != 4 {
		t.Fatalf("after register: %+v", n)
	}
	if !r.Heartbeat("node-1", 1000+30000) {
		t.Fatal("heartbeat of a known node must report true")
	}
	if n, _ := r.Node("node-1"); n.Status != StatusOnline {
		t.Fatalf("still online: %+v", n)
	}
	// +timeout exactly: offline boundary is inclusive (>=).
	r.SweepHeartbeats(1000 + 30000 + HeartbeatTimeoutMS)
	if n, _ := r.Node("node-1"); n.Status != StatusOffline || n.CanAccept() {
		t.Fatalf("a node past the heartbeat window must be offline and refuse work: %+v", n)
	}
	if !r.Heartbeat("node-1", 1000+120000) {
		t.Fatal("a heartbeat of an offline node must succeed")
	}
	if n, _ := r.Node("node-1"); n.Status != StatusOnline {
		t.Fatalf("a heartbeat must bring the node back online: %+v", n)
	}
	if r.Heartbeat("missing", 1) {
		t.Fatal("a heartbeat for an unknown node must report false")
	}
}

func TestAutoDispatchPicksLeastBusyMatchingOrQueues(t *testing.T) {
	r := New()
	r.Register("node-a", "A", []string{"gpu"}, 2, 1000)
	r.Register("node-b", "B", []string{"gpu"}, 4, 1000)
	r.Register("node-c", "C", []string{"cpu"}, 4, 1000)

	if d := r.DispatchAuto("task-1", []string{"gpu"}); d.Kind != "assign" || d.Target != "node-b" {
		t.Fatalf("must pick the least busy gpu node: %+v", d)
	}
	if n, _ := r.Node("node-b"); n.ActiveTasks != 1 {
		t.Fatalf("node-b must have one active: %+v", n)
	}
	if d := r.DispatchAuto("task-2", []string{"cpu"}); d.Kind != "assign" || d.Target != "node-c" {
		t.Fatalf("only node-c has cpu: %+v", d)
	}
	if d := r.DispatchAuto("task-3", []string{"fpga"}); d.Kind != "queue" {
		t.Fatalf("no capability match must queue: %+v", d)
	}
}

func TestAutoDispatchTiesByMachineIDDeterministically(t *testing.T) {
	for i := 0; i < 20; i++ {
		r := New()
		r.Register("node-b", "B", []string{"worker"}, 2, 1000)
		r.Register("node-a", "A", []string{"worker"}, 2, 1000)
		r.Register("node-c", "C", []string{"worker"}, 2, 1000)
		d := r.DispatchAuto("t1", []string{"worker"})
		if d.Kind != "assign" || d.Target != "node-a" {
			t.Fatalf("equal idle slots must pick the smallest id, got %+v", d)
		}
	}
}

func TestConcurrencyCapBlocksAndReleaseFreesSlot(t *testing.T) {
	r := New()
	r.Register("solo", "S", []string{"any"}, 1, 1000)
	if d := r.DispatchAuto("t1", []string{"any"}); d.Kind != "assign" || d.Target != "solo" {
		t.Fatalf("first must assign: %+v", d)
	}
	if d := r.DispatchAuto("t2", []string{"any"}); d.Kind != "queue" {
		t.Fatalf("full node must queue: %+v", d)
	}
	if refusal := r.ReleaseSlot("solo", "t1", 1); refusal != "" {
		t.Fatalf("release with the granted version must succeed: %q", refusal)
	}
	if n, _ := r.Node("solo"); n.IdleSlots() != 1 {
		t.Fatalf("release must free the slot: %+v", n)
	}
	if d := r.DispatchAuto("t2", []string{"any"}); d.Kind != "assign" || d.Target != "solo" {
		t.Fatalf("after release t2 must dispatch: %+v", d)
	}
}

func TestTargetedDispatchToOfflineOrFullQueues(t *testing.T) {
	r := New()
	r.Register("remote-box", "R", []string{"linux"}, 2, 1000)
	r.SweepHeartbeats(1000 + HeartbeatTimeoutMS + 50)
	if d := r.DispatchTargeted("t1", "remote-box", []string{"linux"}); d.Kind != "queue" {
		t.Fatalf("a targeted offline machine must queue, never be forced: %+v", d)
	}
	// unknown machine is rejected
	if d := r.DispatchTargeted("t1", "nope", nil); d.Kind != "rejected" || d.Reason != "machine_not_found" {
		t.Fatalf("unknown machine must be rejected: %+v", d)
	}
	// capability mismatch is rejected
	r.Register("gpu-box", "G", []string{"gpu"}, 2, 1000)
	if d := r.DispatchTargeted("t1", "gpu-box", []string{"npu"}); d.Kind != "rejected" || d.Reason != "capability_mismatch" {
		t.Fatalf("a capability mismatch must be rejected: %+v", d)
	}
	// online + capable assigns
	if d := r.DispatchTargeted("t1", "gpu-box", []string{"gpu"}); d.Kind != "assign" || d.Target != "gpu-box" {
		t.Fatalf("an online capable target must assign: %+v", d)
	}
}

func TestSameTaskIsNeverDispatchedTwice(t *testing.T) {
	r := New()
	r.Register("a", "A", nil, 2, 1000)
	r.Register("b", "B", nil, 2, 1000)
	if d := r.DispatchAuto("t1", nil); d.Kind != "assign" {
		t.Fatalf("first dispatch: %+v", d)
	}
	if d := r.DispatchAuto("t1", nil); d.Kind != "rejected" || d.Reason != "task_already_leased" {
		t.Fatalf("a task already holding a lease must not be dispatched again: %+v", d)
	}
	if d := r.DispatchTargeted("t1", "b", nil); d.Kind != "rejected" || d.Reason != "task_already_leased" {
		t.Fatalf("targeted dispatch of a leased task must also be rejected: %+v", d)
	}
	// Only the original holder took a slot.
	if n, _ := r.Node("b"); n.ActiveTasks != 0 {
		t.Fatalf("no slot leaked to b: %+v", n)
	}
}

func TestReleaseRequiresHolderAndVersionAndStaleReleaseMovesNothing(t *testing.T) {
	r := New()
	r.Register("a", "A", nil, 2, 1000)
	r.Register("b", "B", nil, 2, 1000)
	r.DispatchAuto("t1", nil) // may land on a or b (same id order a)
	// Find the holder via the node that got the slot.
	holder := "a"
	if n, _ := r.Node("a"); n.ActiveTasks == 0 {
		holder = "b"
	}
	other := "b"
	if holder == "b" {
		other = "a"
	}
	if got := r.ReleaseSlot(other, "t1", 1); got != ReleaseNotHolder {
		t.Fatalf("another machine must not release the lease: %q", got)
	}
	if got := r.ReleaseSlot(holder, "t1", 2); got != ReleaseStaleLease {
		t.Fatalf("a stale version must be refused: %q", got)
	}
	if n, _ := r.Node(holder); n.ActiveTasks != 1 {
		t.Fatalf("a refused release must not change the books: %+v", n)
	}
	if got := r.ReleaseSlot(holder, "missing", 1); got != ReleaseNoLease {
		t.Fatalf("releasing a task with no lease must be no_lease: %q", got)
	}
	if got := r.ReleaseSlot(holder, "t1", 1); got != "" {
		t.Fatalf("the holder with the granted version may release: %q", got)
	}
}

func TestPreemptMovesLeaseAndAdvancesVersion(t *testing.T) {
	r := New()
	r.Register("a", "A", nil, 2, 1000)
	r.Register("b", "B", nil, 2, 1000)
	d := r.DispatchAuto("t1", nil)
	old := d.Target
	newM := "b"
	if old == "b" {
		newM = "a"
	}
	version, errCode := r.PreemptTo("t1", newM)
	if errCode != "" || version != 2 {
		t.Fatalf("preempt must advance the version: %d %q", version, errCode)
	}
	if n, _ := r.Node(old); n.ActiveTasks != 0 {
		t.Fatalf("old machine must lose its slot: %+v", n)
	}
	if n, _ := r.Node(newM); n.ActiveTasks != 1 {
		t.Fatalf("new machine must hold the slot: %+v", n)
	}
	if r.VerifyLease("t1", old, 1) {
		t.Fatal("the old machine with the old version must be refused on reconnect")
	}
	if !r.VerifyLease("t1", newM, 2) {
		t.Fatal("the new holder with the new version must verify")
	}
	if r.VerifyLease("t1", "a", 2) && newM != "a" {
		t.Fatal("a non-holder must not verify")
	}
	// The holder with a wrong version must also fail to verify (a stale claim).
	if r.VerifyLease("t1", newM, 1) {
		t.Fatal("the holder with an outdated lease version must not verify")
	}
	if r.VerifyLease("t1", newM, 3) {
		t.Fatal("a version never granted must not verify")
	}
	if r.VerifyLease("unleased", newM, 1) {
		t.Fatal("a task with no lease must not verify")
	}
}

func TestPreemptToBusyOrOfflineTargetLeavesBooksUntouched(t *testing.T) {
	r := New()
	r.Register("a", "A", nil, 2, 1000)
	r.Register("full", "F", nil, 1, 1000)
	// Fill "full".
	if d := r.DispatchTargeted("busy-task", "full", nil); d.Kind != "assign" {
		t.Fatalf("setup: %+v", d)
	}
	// Put t1 on a.
	if d := r.DispatchTargeted("t1", "a", nil); d.Kind != "assign" {
		t.Fatalf("setup2: %+v", d)
	}
	if _, errCode := r.PreemptTo("t1", "full"); errCode != "new_machine_busy_or_offline" {
		t.Fatalf("a full target must refuse preempt: %q", errCode)
	}
	// The failure must not touch the old machine's slot or the lease.
	if n, _ := r.Node("a"); n.ActiveTasks != 1 {
		t.Fatalf("failed preempt must not decrement the old machine: %+v", n)
	}
	if !r.VerifyLease("t1", "a", 1) {
		t.Fatal("the lease must still belong to a at version 1")
	}
	if _, errCode := r.PreemptTo("t1", "missing"); errCode != "new_machine_not_found" {
		t.Fatalf("unknown target: %q", errCode)
	}
	if _, errCode := r.PreemptTo("unleased", "a"); errCode != "task_not_leased" {
		t.Fatalf("unknown task: %q", errCode)
	}
}

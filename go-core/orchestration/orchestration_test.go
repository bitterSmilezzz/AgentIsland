package orchestration

import "testing"

func task(topic, title string) SubTask { return SubTask{Topic: topic, Title: title} }

func TestDecompositionDeduplicatesAndKeepsFirst(t *testing.T) {
	d := Decompose([]SubTask{
		task("web", "修登录页"),
		task("db", "改迁移脚本"),
		task("web", "修 登录页"), // same key after whitespace folding
	})
	if d.AlreadyDone || len(d.Tasks) != 2 {
		t.Fatalf("same topic+title should keep one: %+v", d)
	}
	if d.Tasks[0].Title != "修登录页" || d.Tasks[1].Topic != "db" {
		t.Fatalf("first occurrence must be kept in order: %+v", d.Tasks)
	}
	// Same title in different topics are different tasks.
	d = Decompose([]SubTask{task("web", "迁移"), task("db", "迁移")})
	if d.AlreadyDone || len(d.Tasks) != 2 {
		t.Fatalf("different topics are different tasks: %+v", d)
	}
	// Case is significant: case differences are a human decision.
	d = Decompose([]SubTask{task("web", "Fix"), task("web", "fix")})
	if len(d.Tasks) != 2 {
		t.Fatalf("case differences must not be merged: %+v", d)
	}
	// Empty input is AlreadyDone.
	if !Decompose(nil).AlreadyDone || !Decompose([]SubTask{}).AlreadyDone {
		t.Fatal("an empty input is AlreadyDone")
	}
}

func TestAssignmentRefusesDuplicateButAllowsDifferent(t *testing.T) {
	o := New()
	if r := o.Assign(task("web", "修登录页"), "w1"); r != "" {
		t.Fatalf("first assign must pass: %q", r)
	}
	if r := o.Assign(task("web", "修 登录页"), "w2"); r != RefusalAlreadyAssigned {
		t.Fatalf("a duplicate task must be refused: %q", r)
	}
	if len(o.Assigned) != 1 {
		t.Fatalf("the duplicate must not be added: %+v", o.Assigned)
	}
	if r := o.Assign(task("db", "修登录页"), "w2"); r != "" {
		t.Fatalf("a different topic is a different task: %q", r)
	}
}

func TestWatchingSameTopicWorkerPairIsIdempotent(t *testing.T) {
	o := New()
	if !o.Watch("web", "w1") {
		t.Fatal("first watch registers")
	}
	if o.Watch("web", "w1") {
		t.Fatal("the same pair is not registered twice")
	}
	if !o.Watch("web", "w2") {
		t.Fatal("a different worker is a new watch")
	}
	if len(o.Watched) != 2 {
		t.Fatalf("watched pairs: %+v", o.Watched)
	}
}

func TestStoppedOrExhaustedAcceptsNoNewWork(t *testing.T) {
	o := New()
	if !o.AcceptsNewWork() {
		t.Fatal("fresh orchestration accepts work")
	}
	o.Stopped = true
	if o.AcceptsNewWork() {
		t.Fatal("a stopped orchestration accepts nothing")
	}
	if r := o.Assign(task("web", "a"), "w1"); r != RefusalStopped {
		t.Fatalf("assign after stop: %q", r)
	}

	o2 := New().WithBudget(UnitTasks, 2)
	o2.Spend(1)
	if !o2.AcceptsNewWork() {
		t.Fatal("budget remains: 1")
	}
	o2.Spend(1)
	if o2.AcceptsNewWork() {
		t.Fatal("budget exhausted must not accept new work")
	}
	if r := o2.Assign(task("web", "a"), "w1"); r != RefusalBudgetExhausted {
		t.Fatalf("assign with empty budget: %q", r)
	}
}

func TestBudgetLedgerTracksUnitsAndBlocksOnExhaustion(t *testing.T) {
	o := New().WithBudget(UnitTokens, 100)
	if o.BudgetLedger.Unit != UnitTokens || o.BudgetLedger.Remaining() != 100 {
		t.Fatalf("ledger: %+v", o.BudgetLedger)
	}
	o.Spend(30)
	if o.BudgetLedger.Remaining() != 70 || o.BudgetLedger.Exhausted() {
		t.Fatalf("after spend 30: %+v", o.BudgetLedger)
	}
	if o.RemainingBudget == nil || *o.RemainingBudget != 70 {
		t.Fatalf("legacy remaining must sync: %v", o.RemainingBudget)
	}
	o.Spend(70)
	if !o.BudgetLedger.Exhausted() || o.AcceptsNewWork() {
		t.Fatalf("exhausted: %+v", o.BudgetLedger)
	}
	o.Spend(1000) // overspend saturates, never wraps
	if o.BudgetLedger.Remaining() != 0 {
		t.Fatalf("overspend must leave zero remaining: %+v", o.BudgetLedger)
	}
}

func TestMemoryReadableOnlyWithinItsTopic(t *testing.T) {
	o := New()
	mem := []MemoryScope{{Topic: "web", Content: "a"}, {Topic: "web", Content: "b"}}
	got, r := o.ReadMemory("web", mem)
	if r != "" || len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("same-topic memories must pass: %v %q", got, r)
	}
	mixed := []MemoryScope{{Topic: "web", Content: "a"}, {Topic: "db", Content: "secret"}}
	if _, r := o.ReadMemory("web", mixed); r != RefusalCrossTopicMemory {
		t.Fatalf("a cross-topic memory must refuse the read: %q", r)
	}
}

func TestWorkerFailureDoesNotAutoReassignAndNeedsManualIntervention(t *testing.T) {
	o := New()
	tk := task("web", "修登录页")
	if r := o.Assign(tk, "w1"); r != "" {
		t.Fatalf("assign: %q", r)
	}
	id := o.RecordFailure(tk, "w1", "timeout")
	if id != "inc-1" || len(o.Incidents) != 1 {
		t.Fatalf("incident: %q %+v", id, o.Incidents)
	}
	// Failure does not remove the assignment: the task cannot be concurrently re-dispatched.
	if r := o.Assign(tk, "w2"); r != RefusalAlreadyAssigned {
		t.Fatalf("the failed task is still assigned: %q", r)
	}
	if len(o.Incidents) != 1 || o.Incidents[0].Reassigned {
		t.Fatalf("no automatic reassignment may happen: %+v", o.Incidents)
	}
}

func TestManualReassignmentRules(t *testing.T) {
	mk := func() (*Orchestration, string) {
		o := New()
		tk := task("web", "修登录页")
		o.Assign(tk, "w1")
		id := o.RecordFailure(tk, "w1", "timeout")
		return o, id
	}

	o, id := mk()
	if _, r := o.ManualReassign("inc-404", "w2"); r != RefusalIncidentNotFound {
		t.Fatalf("unknown incident: %q", r)
	}
	if _, r := o.ManualReassign(id, "w1"); r != RefusalSameWorkerReassign {
		t.Fatalf("same worker: %q", r)
	}
	got, r := o.ManualReassign(id, "w2")
	if r != "" || got.Title != "修登录页" {
		t.Fatalf("manual reassign: %+v %q", got, r)
	}
	if !o.Incidents[0].Reassigned {
		t.Fatal("the incident must be marked reassigned")
	}
	if _, r := o.ManualReassign(id, "w3"); r != RefusalAlreadyReassigned {
		t.Fatalf("already reassigned: %q", r)
	}

	// Stopped / budget exhausted refuse manual reassignment too.
	o2, id2 := mk()
	o2.Stopped = true
	if _, r := o2.ManualReassign(id2, "w2"); r != RefusalStopped {
		t.Fatalf("stopped: %q", r)
	}
	o3, id3 := mk()
	o3.WithBudget(UnitTasks, 0)
	if _, r := o3.ManualReassign(id3, "w2"); r != RefusalBudgetExhausted {
		t.Fatalf("exhausted budget: %q", r)
	}
}

func TestWorkerCheckinTracksFreshnessAndStaleness(t *testing.T) {
	o := New()
	// Never checked in: not stale (not yet ready).
	if o.IsWorkerStale("w1", 100000, CheckinTimeoutMS) {
		t.Fatal("a worker that never checked in must not be stale")
	}
	o.Checkin("w1", 1000)
	if o.IsWorkerStale("w1", 1000+CheckinTimeoutMS-1, CheckinTimeoutMS) {
		t.Fatal("inside the window must not be stale")
	}
	// Exactly at the timeout boundary is stale (>=).
	if !o.IsWorkerStale("w1", 1000+CheckinTimeoutMS, CheckinTimeoutMS) {
		t.Fatal("at the timeout boundary must be stale")
	}
	o.Checkin("w1", 5000)
	if o.IsWorkerStale("w1", 5000, CheckinTimeoutMS) {
		t.Fatal("a fresh check-in must clear staleness")
	}
}

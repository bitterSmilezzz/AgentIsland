package cleaner

import (
	"testing"

	"agentisland.local/core/trees"
)

// SUP-01: the kill plan. Every case below is a safety rule from the archive, and
// the refusals matter more than the signals: a plan that lets one wrong process
// through takes down a program the operator never pointed at.
//
// The pids here are all above MinTargetPID. That constant is 100 in this port and
// 2 in the archive, so the archive numeric examples (10/11/12/50) would all be
// refused as protected and would prove nothing about the rules below. The
// protected case therefore gets its own test rather than being implied by every
// other test accidentally landing in the same branch.

func planHit(pid, ppid int, name string) trees.Hit {
	return trees.Hit{PID: uint32(pid), PPID: uint32(ppid), Name: name, Path: "/usr/local/bin/" + name}
}

func planAnomaly(pid, ppid int, commandPath string, kind AnomalyType) Anomaly {
	return Anomaly{PID: pid, PPID: ppid, ProfileID: "p", AgentName: "P", CommandPath: commandPath, Type: kind}
}

func planNoOwn() map[int]bool         { return map[int]bool{} }
func planNoActivity() map[string]bool { return map[string]bool{} }

func planInput(anomalies []Anomaly, scanned, fresh []trees.Hit, batch bool) PlanInput {
	return PlanInput{
		Anomalies:      anomalies,
		Scanned:        scanned,
		Fresh:          fresh,
		Own:            planNoOwn(),
		RecentlyActive: planNoActivity(),
		Batch:          batch,
	}
}

func TestPlanSignalsTheTreeChildrenFirst(t *testing.T) {
	table := []trees.Hit{planHit(110, 105, "npm"), planHit(111, 110, "node"), planHit(112, 111, "esbuild")}
	a := planAnomaly(110, 105, "/opt/homebrew/bin/npm", AnomalyHung)
	p := Plan(planInput([]Anomaly{a}, table, table, true))
	want := []int{112, 111, 110}
	if got := p.SignalTargets(); len(got) != len(want) {
		t.Fatalf("signal targets: got %v want %v (steps %+v)", got, want, p.Steps)
	}
	for index, pid := range want {
		if p.SignalTargets()[index] != pid {
			t.Fatalf("signal targets: got %v want %v", p.SignalTargets(), want)
		}
	}
	if p.Signals() != 3 {
		t.Fatalf("Signals() = %d, want 3", p.Signals())
	}
}

func TestPlanRefusesAPidReusedBetweenScanAndKill(t *testing.T) {
	scanned := []trees.Hit{planHit(110, 105, "npm")}
	// Between the scan and the signal the same pid became a different program.
	fresh := []trees.Hit{planHit(110, 105, "postgres")}
	a := planAnomaly(110, 105, "/opt/homebrew/bin/npm", AnomalyHung)
	p := Plan(planInput([]Anomaly{a}, scanned, fresh, true))
	if got := p.SignalTargets(); len(got) != 0 {
		t.Fatalf("a reused pid must not be signalled, got %v", got)
	}
	if p.Steps[0].Action != PlanPidReused {
		t.Fatalf("action = %q, want %q", p.Steps[0].Action, PlanPidReused)
	}
}

func TestPlanRefusesAnAnomalyWithoutARecordedIdentity(t *testing.T) {
	// This is the rule that prevents an unverified kill: an empty identity is not
	// "nothing to compare, so proceed".
	table := []trees.Hit{planHit(110, 105, "npm")}
	a := planAnomaly(110, 105, "", AnomalyHung)
	p := Plan(planInput([]Anomaly{a}, table, table, true))
	if got := p.SignalTargets(); len(got) != 0 {
		t.Fatalf("an unrecorded identity must not be signalled, got %v", got)
	}
	if p.Steps[0].Action != PlanNoIdentity {
		t.Fatalf("action = %q, want %q", p.Steps[0].Action, PlanNoIdentity)
	}
}

func TestPlanSkipsAProcessThatLeftDuringTheRecheck(t *testing.T) {
	scanned := []trees.Hit{planHit(110, 105, "npm")}
	a := planAnomaly(110, 105, "/opt/homebrew/bin/npm", AnomalyHung)
	p := Plan(planInput([]Anomaly{a}, scanned, nil, true))
	if p.Steps[0].Action != PlanGone {
		t.Fatalf("action = %q, want %q", p.Steps[0].Action, PlanGone)
	}
	if got := p.SignalTargets(); len(got) != 0 {
		t.Fatalf("a departed process must not be signalled, got %v", got)
	}
}

func TestPlanTreatsAZombieTargetAsAlreadyGone(t *testing.T) {
	scanned := []trees.Hit{planHit(110, 105, "npm")}
	fresh := []trees.Hit{planHit(110, 105, "npm")}
	fresh[0].Zombie = true
	a := planAnomaly(110, 105, "/opt/homebrew/bin/npm", AnomalyHung)
	p := Plan(planInput([]Anomaly{a}, scanned, fresh, true))
	if p.Steps[0].Action != PlanGone {
		t.Fatalf("a zombie must be reported gone, got %q", p.Steps[0].Action)
	}
	if got := p.SignalTargets(); len(got) != 0 {
		t.Fatalf("a zombie must not be signalled, got %v", got)
	}
}

func TestPlanRefusesProtectedPids(t *testing.T) {
	// pid 1 is launchd and pid 0 means "any process group" to kill(2). The floor is
	// checked before the identity question, so even a well-identified anomaly cannot
	// reach a signal here.
	//
	// Each case feeds a table holding only that pid. A protected root with children
	// would still plan its children -- that is the archive's behaviour and it is
	// pinned separately below -- so mixing the two here would hide which rule fired.
	for _, pid := range []int{1, 99, 100} {
		table := []trees.Hit{planHit(pid, 0, "agent")}
		table[0].Path = "/usr/local/bin/agent"
		a := planAnomaly(pid, 0, "/usr/local/bin/agent", AnomalyHung)
		p := Plan(planInput([]Anomaly{a}, table, table, true))
		if got := p.SignalTargets(); len(got) != 0 {
			t.Fatalf("pid %d must not be signalled, got %v", pid, got)
		}
		if len(p.Steps) != 1 || p.Steps[0].Action != PlanProtectedPid {
			t.Fatalf("pid %d plan = %+v, want one %q step", pid, p.Steps, PlanProtectedPid)
		}
	}
}

func TestPlanRefusesAProtectedRootButStillPlansItsChildren(t *testing.T) {
	// The floor protects the PID, not the subtree: a descendant above the floor is
	// its own answer. Pinning this keeps the refusal honest -- it is a per-pid rule,
	// not a "skip this anomaly" rule, and the difference shows up in the receipt.
	table := []trees.Hit{planHit(100, 0, "agent"), planHit(101, 100, "helper")}
	table[0].Path = "/usr/local/bin/agent"
	table[1].Path = "/usr/local/bin/helper"
	a := planAnomaly(100, 0, "/usr/local/bin/agent", AnomalyHung)
	p := Plan(planInput([]Anomaly{a}, table, table, true))
	if got := p.SignalTargets(); len(got) != 1 || got[0] != 101 {
		t.Fatalf("signal targets = %v, want [101]", got)
	}
	for _, step := range p.Steps {
		if step.PID == 100 && step.Action != PlanProtectedPid {
			t.Fatalf("root action = %q, want %q", step.Action, PlanProtectedPid)
		}
	}
}

func TestPlanNeverSignalsItselfOrItsTerminal(t *testing.T) {
	table := []trees.Hit{planHit(4242, 400, "agentisland"), planHit(400, 1, "zsh")}
	a := planAnomaly(4242, 400, "/usr/local/bin/agentisland", AnomalyHung)
	in := planInput([]Anomaly{a}, table, table, true)
	in.Own = map[int]bool{4242: true, 400: true}
	p := Plan(in)
	if got := p.SignalTargets(); len(got) != 0 {
		t.Fatalf("killing our own ancestor is killing the terminal, got %v", got)
	}
	if p.Steps[0].Action != PlanOwnProcess {
		t.Fatalf("action = %q, want %q", p.Steps[0].Action, PlanOwnProcess)
	}
}

func TestPlanRefusesOrphansInBatchAndStillNeedsEvidenceWhenNamed(t *testing.T) {
	scanned := []trees.Hit{planHit(150, 1, "node")}
	a := planAnomaly(150, 1, "/opt/homebrew/bin/node", AnomalyOrphan)
	// A batch run has no named targets, so an orphan never enters it.
	batch := Plan(planInput([]Anomaly{a}, scanned, scanned, true))
	if got := batch.SignalTargets(); len(got) != 0 {
		t.Fatalf("a batch run must not signal an orphan, got %v", got)
	}
	if batch.Steps[0].Action != PlanOrphanNeedsNaming {
		t.Fatalf("action = %q, want %q", batch.Steps[0].Action, PlanOrphanNeedsNaming)
	}
	// Naming it one by one still requires the activity evidence.
	named := Plan(planInput([]Anomaly{a}, scanned, scanned, false))
	if named.Steps[0].Action != PlanOrphanNoEvidence {
		t.Fatalf("action = %q, want %q", named.Steps[0].Action, PlanOrphanNoEvidence)
	}
	if got := named.SignalTargets(); len(got) != 0 {
		t.Fatalf("an orphan without evidence must not be signalled, got %v", got)
	}
	// Evidence says the profile is working somewhere: it is a service launchd
	// keeps alive, not a leftover, so naming it is enough to act.
	in := planInput([]Anomaly{a}, scanned, scanned, false)
	in.RecentlyActive = map[string]bool{"p": true}
	if got := Plan(in).SignalTargets(); len(got) != 1 || got[0] != 150 {
		t.Fatalf("a named orphan with evidence: got %v want [150]", got)
	}
}

func TestPlanBlocksOnlyAReusedDescendantNotTheWholeTree(t *testing.T) {
	scanned := []trees.Hit{planHit(110, 105, "npm"), planHit(111, 110, "node")}
	fresh := []trees.Hit{planHit(110, 105, "npm"), planHit(111, 110, "curl")}
	a := planAnomaly(110, 105, "/opt/homebrew/bin/npm", AnomalyHung)
	p := Plan(planInput([]Anomaly{a}, scanned, fresh, true))
	if got := p.SignalTargets(); len(got) != 1 || got[0] != 110 {
		t.Fatalf("the parent must still be taken, got %v want [110]", got)
	}
	for _, step := range p.Steps {
		if step.PID == 111 && step.Action != PlanPidReused {
			t.Fatalf("descendant 111 action = %q, want %q", step.Action, PlanPidReused)
		}
	}
}

func TestPlanVerifiesTheRootAgainstTheAnomalyIdentity(t *testing.T) {
	// The baseline for the root is the identity the ANOMALY recorded, not the one
	// the scan table holds. The two are made to disagree in the discriminating
	// direction: the scan table and the fresh table agree with each other, so only
	// the recorded identity can refuse this step.
	//
	// If that baseline drifted back to "look it up in the scan table", this plan
	// would signal a process that is not the one the operator was shown, which is
	// the exact failure the recorded identity exists to catch.
	scanned := []trees.Hit{planHit(110, 105, "npm")}
	scanned[0].Path = "/usr/local/bin/npm"
	fresh := []trees.Hit{planHit(110, 105, "npm")}
	fresh[0].Path = "/usr/local/bin/npm"
	a := planAnomaly(110, 105, "/usr/local/bin/npm-old", AnomalyHung)
	p := Plan(planInput([]Anomaly{a}, scanned, fresh, true))
	if p.Steps[0].Action != PlanPidReused {
		t.Fatalf("action = %q, want %q: the recorded identity is the baseline", p.Steps[0].Action, PlanPidReused)
	}
	if got := p.SignalTargets(); len(got) != 0 {
		t.Fatalf("signal targets = %v, want none", got)
	}
	if p.Steps[0].Identity != "/usr/local/bin/npm-old" {
		t.Fatalf("identity = %q, want the anomaly recorded one", p.Steps[0].Identity)
	}
}

func TestPlanVerifiesADescendantAgainstTheFreshTable(t *testing.T) {
	scanned := []trees.Hit{planHit(110, 105, "npm"), planHit(111, 110, "node")}
	fresh := []trees.Hit{planHit(110, 105, "npm"), planHit(111, 110, "curl")}
	a := planAnomaly(110, 105, "/opt/homebrew/bin/npm", AnomalyHung)
	p := Plan(planInput([]Anomaly{a}, scanned, fresh, true))
	var descendant *KillStep
	for index := range p.Steps {
		if p.Steps[index].PID == 111 {
			descendant = &p.Steps[index]
		}
	}
	if descendant == nil {
		t.Fatalf("the descendant must appear in the plan: %+v", p.Steps)
	}
	if descendant.Action != PlanPidReused {
		t.Fatalf("descendant action = %q, want %q", descendant.Action, PlanPidReused)
	}
	// The baseline comes from the scan table: a descendant has no anomaly of its own.
	if descendant.Identity != "/usr/local/bin/node" {
		t.Fatalf("descendant identity = %q, want the scanned path", descendant.Identity)
	}
}

func TestPlanSignalsOneStepPerPid(t *testing.T) {
	// Two reports can name the same pid. Signalling it twice is not what a receipt
	// should claim, and de-duplication must not reorder the rest.
	table := []trees.Hit{planHit(110, 105, "npm"), planHit(111, 110, "node")}
	a := planAnomaly(110, 105, "/opt/homebrew/bin/npm", AnomalyHung)
	b := planAnomaly(110, 105, "/opt/homebrew/bin/npm", AnomalyHung)
	b.ProfileID = "q"
	p := Plan(planInput([]Anomaly{a, b}, table, table, true))
	seen := map[int]int{}
	for _, step := range p.Steps {
		seen[step.PID]++
	}
	for pid, count := range seen {
		if count != 1 {
			t.Fatalf("pid %d appears %d times, want 1 (steps %+v)", pid, count, p.Steps)
		}
	}
	if got := p.SignalTargets(); len(got) != 2 {
		t.Fatalf("two distinct pids must be signalled once each, got %v", got)
	}
}

func TestLooksOrphanNeedsBothAHalf(t *testing.T) {
	a := planAnomaly(150, 1, "/usr/local/bin/node", AnomalyOrphan)
	if !LooksOrphan(a, planNoActivity()) {
		t.Fatal("ppid=1 without evidence is an orphan")
	}
	if LooksOrphan(a, map[string]bool{"p": true}) {
		t.Fatal("launchd keeps services alive, and those always have activity evidence")
	}
	other := planAnomaly(150, 42, "/usr/local/bin/node", AnomalyOrphan)
	if LooksOrphan(other, planNoActivity()) {
		t.Fatal("a process whose parent is still there is not an orphan")
	}
}

func TestOnlySignalPermitsASignalAndEveryActionIsLabelled(t *testing.T) {
	// The label is what an operator reads, so an action without one would render as
	// a raw enum value in the list. Signals() has exactly one true answer, which is
	// what execute() filters on.
	actions := []PlanAction{PlanSignal, PlanPidReused, PlanNoIdentity, PlanGone, PlanProtectedPid, PlanOwnProcess, PlanOrphanNoEvidence, PlanOrphanNeedsNaming}
	for _, action := range actions {
		if action.Label() == "" || action.Label() == string(action) {
			t.Fatalf("%q has no operator label", action)
		}
		if action.Signals() != (action == PlanSignal) {
			t.Fatalf("%q Signals() = %v", action, action.Signals())
		}
	}
}

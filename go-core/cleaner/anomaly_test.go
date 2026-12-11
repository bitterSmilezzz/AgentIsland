package cleaner

import (
	"testing"

	"agentisland.local/core/agents"
)

// SUP-01: the anomaly classifier. Every case here is a rule from the archive,
// and the ones that produce nothing matter as much as the ones that do -- a
// classifier that reports too much is how a cleanup tool kills an app.

func anomalyProfile(floor *float64) agents.AgentProfile {
	return agents.AgentProfile{ID: "p", Name: "P", ProcessNames: []string{"P"}, CPUFloor: floor}
}

func float(v float64) *float64 { return &v }
func truth(v bool) *bool       { return &v }

func TestClassifyNeverConsidersSystemOrAppProcesses(t *testing.T) {
	profile := anomalyProfile(float(20))
	cases := []struct {
		name string
		in   ClassifyInput
	}{
		{"launchd", ClassifyInput{PID: 1, Name: "P", Path: "/sbin/launchd"}},
		{"a zombie", ClassifyInput{PID: 500, PPID: 1, Name: "P", Path: "/usr/local/bin/P", Hung: truth(true), CPUPercent: float(99), Activity: ActivityInactive, Zombie: true}},
		{"below the target floor", ClassifyInput{PID: 99, Name: "P", Path: "/usr/local/bin/P", Hung: truth(true), CPUPercent: float(99)}},
		{"a standard app bundle", ClassifyInput{PID: 500, Name: "P", Path: "/Applications/P.app/Contents/MacOS/P", Hung: truth(true), CPUPercent: float(99)}},
		{"a name that does not match", ClassifyInput{PID: 500, Name: "Other", Path: "/usr/local/bin/Other", Hung: truth(true), CPUPercent: float(99)}},
	}
	for _, c := range cases {
		if a, ok := Classify(profile, c.in); ok {
			t.Errorf("%s: must never be an anomaly, got %+v", c.name, a)
		}
	}
}

func TestClassifyHungNeedsTheVerdictAndABreachedFloor(t *testing.T) {
	profile := anomalyProfile(float(20))
	base := ClassifyInput{PID: 500, Name: "P", Path: "/usr/local/bin/P", CPUPercent: float(50)}
	// The engine's three-state verdict is the first half: nil means the window
	// is not old enough, and "not measured" must not become "hung".
	base.Hung = nil
	if _, ok := Classify(profile, base); ok {
		t.Fatalf("an unmeasured window must not produce a hung verdict")
	}
	// false means the window elapsed and the answer is "not hung".
	base.Hung = truth(false)
	if _, ok := Classify(profile, base); ok {
		t.Fatalf("a measured non-hung process must not be reported")
	}
	// true plus a CPU above the floor is the anomaly.
	base.Hung = truth(true)
	a, ok := Classify(profile, base)
	if !ok || a.Type != AnomalyHung {
		t.Fatalf("a hung process over its floor: %+v ok=%v", a, ok)
	}
	if a.CommandPath != base.Path || a.PID != base.PID {
		t.Fatalf("the anomaly must carry the scan-time identity: %+v", a)
	}
	// true with a CPU at or below the floor is not: hung is about sustained
	// overuse, and a process sitting under its own floor is doing its job.
	base.CPUPercent = float(20)
	if a, ok := Classify(profile, base); ok {
		t.Fatalf("at the floor must not be an anomaly: %+v", a)
	}
}

func TestClassifyHungWithoutADeclaredFloorProducesNothing(t *testing.T) {
	// No floor is no basis for the comparison. Inventing one would be a
	// threshold with no source, which is the failure this repo keeps recording.
	profile := anomalyProfile(nil)
	in := ClassifyInput{PID: 500, Name: "P", Path: "/usr/local/bin/P", Hung: truth(true), CPUPercent: float(99)}
	if _, ok := Classify(profile, in); ok {
		t.Fatalf("an undeclared CPU floor must not produce a verdict")
	}
	// An unmeasured CPU is also no basis, even with a floor.
	profile = anomalyProfile(float(20))
	in.CPUPercent = nil
	if _, ok := Classify(profile, in); ok {
		t.Fatalf("an unmeasured CPU must not produce a verdict")
	}
}

func TestClassifyOrphanNeedsNoRecentActivity(t *testing.T) {
	profile := anomalyProfile(float(20))
	in := ClassifyInput{PID: 500, PPID: 1, Name: "P", Path: "/usr/local/bin/P"}
	// Detached from launchd but still writing session files: it is working,
	// just not from a terminal. Reporting it would be a false accusation.
	in.Activity = ActivityRecent
	if _, ok := Classify(profile, in); ok {
		t.Fatalf("a recently active profile must not be called an orphan")
	}
	in.Activity = ActivityUnknown
	if _, ok := Classify(profile, in); ok {
		t.Fatal("unknown activity cannot establish an orphan")
	}
	in.Activity = ActivityInactive
	a, ok := Classify(profile, in)
	if !ok || a.Type != AnomalyOrphan {
		t.Fatalf("a parentless idle process: %+v ok=%v", a, ok)
	}
	// A process whose parent is not launchd is somebody's child: not an orphan.
	in.PPID = 300
	if a, ok := Classify(profile, in); ok {
		t.Fatalf("PPID 300 must not be an orphan: %+v", a)
	}
	// A profile that declares no process names has no basis to claim one.
	in.PPID = 1
	empty := agents.AgentProfile{ID: "q", Name: "Q"}
	if a, ok := Classify(empty, in); ok {
		t.Fatalf("a name-less profile must not claim a process: %+v", a)
	}
}

func TestOrphansAreNeverBatchCleanable(t *testing.T) {
	// The archive's rule: a batch run may only take what it can justify without
	// naming a specific process. An orphan needs to be named one by one.
	if (Anomaly{Type: AnomalyOrphan}).BatchCleanable() {
		t.Fatal("an orphan must not enter a batch run")
	}
	if !(Anomaly{Type: AnomalyHung}).BatchCleanable() {
		t.Fatal("a hung process may enter a batch run")
	}
}

//go:build darwin && cgo

package main

import (
	"strings"
	"testing"
	"time"

	"agentisland.local/core/cleaner"
)

func anomalyFixture() []cleaner.Anomaly {
	return []cleaner.Anomaly{
		{PID: 101, ProfileID: "codex", Type: cleaner.AnomalyHung, AgentName: "Codex"},
		{PID: 102, ProfileID: "claude", Type: cleaner.AnomalyHung, AgentName: "Claude"},
		{PID: 103, ProfileID: "codex", Type: cleaner.AnomalyOrphan, AgentName: "Codex"},
	}
}

// selectAnomalies is the operator's target list turned into rows. A pid, a
// profile id or a type label all name the same row; an unmatched target is an
// error rather than an empty run, because silently doing nothing looks exactly
// like "there was nothing to do". No targets means the default batch set:
// orphans are never included (see cleaner.Anomaly.BatchCleanable).
func TestSelectAnomaliesByPIDProfileAndLabel(t *testing.T) {
	all := anomalyFixture()

	// No targets: the default batch excludes the orphan.
	got, err := selectAnomalies(all, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].PID != 101 || got[1].PID != 102 {
		t.Fatalf("default batch must be the hung rows only: %+v", got)
	}

	// A pid names one row, even an orphan one: the operator asked for it.
	got, err = selectAnomalies(all, []string{"103"})
	if err != nil || len(got) != 1 || got[0].PID != 103 {
		t.Fatalf("pid target: %+v %v", got, err)
	}

	// A profile id matches every row of that profile, measured by case.
	got, err = selectAnomalies(all, []string{" CODEX "})
	if err != nil || len(got) != 2 {
		t.Fatalf("profile id target must match all of its rows: %+v %v", got, err)
	}

	// A type label selects by the human-facing phrase.
	got, err = selectAnomalies(all, []string{"孤儿进程"})
	if err != nil || len(got) != 1 || got[0].PID != 103 {
		t.Fatalf("type label target: %+v %v", got, err)
	}

	// Mixed targets union, not intersect.
	got, err = selectAnomalies(all, []string{"101", "孤儿进程"})
	if err != nil || len(got) != 2 {
		t.Fatalf("mixed targets must union: %+v %v", got, err)
	}

	// An unmatched target is refused by name, not answered with an empty list.
	if _, err := selectAnomalies(all, []string{"no-such-target"}); err == nil || !strings.Contains(err.Error(), "没有匹配的可清理目标") {
		t.Fatalf("an unmatched target must be an error, got %v", err)
	}
}

// cleanShouldSignal is the one place that decides whether a run may send a
// signal: a preview never does, and a plan with no signallable steps never does.
func TestCleanShouldSignalNeverSignalsOnPreviewOrEmptyPlan(t *testing.T) {
	step := []cleaner.KillStep{{PID: 1}}
	if cleanShouldSignal(true, step) {
		t.Fatal("a preview must never signal")
	}
	if cleanShouldSignal(false, nil) || cleanShouldSignal(false, []cleaner.KillStep{}) {
		t.Fatal("an empty plan must never signal")
	}
	if !cleanShouldSignal(false, step) {
		t.Fatal("a real plan with a killable step may signal")
	}
}

func TestPreviewLabelDistinguishesPreviewFromExecution(t *testing.T) {
	if got := previewLabel(true); !strings.Contains(got, "预览") {
		t.Fatalf("a preview label must say preview, got %q", got)
	}
	if got := previewLabel(false); got == previewLabel(true) || strings.Contains(got, "预览") {
		t.Fatalf("an execution label must not say preview, got %q", got)
	}
}

// activityOf maps each configured root set to the cleaner's session activity.
// It must answer for every configured profile id (with a definite value) so the
// classifier never mistakes "no key" for "no recent activity".
func TestActivityOfAnswersForEveryConfiguredProfile(t *testing.T) {
	now := time.Date(2026, 12, 2, 11, 20, 5, 0, time.UTC)
	root := t.TempDir()
	activity := activityOf(map[string][]string{"codex": {root}, "claude": nil}, now)
	if len(activity) != 2 {
		t.Fatalf("every configured profile must have an answer: %+v", activity)
	}
	if _, ok := activity["codex"]; !ok {
		t.Fatal("missing codex")
	}
	if _, ok := activity["claude"]; !ok {
		t.Fatal("missing claude")
	}
}

// hitsOf turns process samples into the tree-model hits the cleaner consumes.
func TestHitsOfKeepsTheIdentityFields(t *testing.T) {
	got := hitsOf([]processSample{{pid: 7, ppid: 1, name: "codex", path: "/bin/codex", memory: 4096}})
	if len(got) != 1 || got[0].PID != 7 || got[0].PPID != 1 || got[0].Name != "codex" || got[0].Path != "/bin/codex" || got[0].Memory != 4096 {
		t.Fatalf("hit fields: %+v", got)
	}
}

//go:build darwin && cgo

package main

import (
	"strings"
	"testing"

	"agentisland.local/core/agents"
)

// SUP-01 / GW-09: what a run with nothing to clean is allowed to claim.
//
// "没有需要清理的异常" overstated the evidence twice: the scan answers only the orphan
// question, and sustained load needs a continuous window it never takes. Eight
// built-in profiles declare no CPU floor, so they can never produce that verdict
// at all -- and a blanket "nothing to clean" read as if they had been checked.

func profileWithFloor(id string, floor float64) agents.AgentProfile {
	value := floor
	return agents.AgentProfile{ID: id, Name: id, ProcessNames: []string{id}, CPUFloor: &value}
}

func profileWithoutFloor(id string) agents.AgentProfile {
	return agents.AgentProfile{ID: id, Name: id, ProcessNames: []string{id}}
}

func profileWithoutNames(id string) agents.AgentProfile {
	return agents.AgentProfile{ID: id, Name: id}
}

func TestNoFloorProfilesNamesOnlyProfilesThatCanBeJudged(t *testing.T) {
	// A profile with no process names is never matched to a process, so it is not an
	// uncovered candidate -- listing it would report a gap that does not exist.
	profiles := []agents.AgentProfile{
		profileWithFloor("claude", 20),
		profileWithoutFloor("codex"),
		profileWithoutFloor("dsh"),
		profileWithoutNames("cline"),
	}
	got := noFloorProfiles(profiles)
	if len(got) != 2 || got[0] != "codex" || got[1] != "dsh" {
		t.Fatalf("uncovered profiles = %v, want [codex dsh] in that order", got)
	}
	// A second input built in the opposite order must print the same sentence: the
	// order is a property of the ids, not of how the profile list was assembled.
	// Without this, an unsorted implementation passes whenever the input happens to
	// be sorted already.
	reversed := []agents.AgentProfile{
		profileWithoutFloor("zsh-agent"),
		profileWithoutNames("cline"),
		profileWithoutFloor("aider"),
		profileWithoutFloor("codex"),
	}
	second := noFloorProfiles(reversed)
	if len(second) != 3 || second[0] != "aider" || second[1] != "codex" || second[2] != "zsh-agent" {
		t.Fatalf("uncovered profiles = %v, want [aider codex zsh-agent]", second)
	}
}

func TestEmptyCleanReportDoesNotClaimTheOtherHalf(t *testing.T) {
	// The sentence must not say "no anomalies": that would claim sustained load was
	// checked. It has to say what was checked, and what it would take to check the
	// rest.
	report := emptyCleanReport([]string{"codex"})
	if strings.Contains(report, "没有需要清理的异常") {
		t.Fatalf("the blanket claim came back:\n%s", report)
	}
	for _, want := range []string{"未发现疑似孤儿进程", "持续高负载不在本次判据范围内", "check --observe", "codex"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report does not say %q:\n%s", want, report)
		}
	}
}

func TestEmptyCleanReportOmitsAnEmptyProfileList(t *testing.T) {
	// When every profile declares a floor there is nothing to disclaim, and an empty
	// list would read as a missing name rather than as "all were covered".
	report := emptyCleanReport(nil)
	if strings.Contains(report, "下列档案") {
		t.Fatalf("an empty list must not be announced:\n%s", report)
	}
	if !strings.Contains(report, "持续高负载不在本次判据范围内") {
		t.Fatalf("the scope sentence is not optional:\n%s", report)
	}
}

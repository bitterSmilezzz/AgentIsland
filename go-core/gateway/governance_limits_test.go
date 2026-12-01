package gateway

import (
	"encoding/json"
	"strings"
	"testing"

	"agentisland.local/core/gateway/ledger"
)

// stageProbe builds a governance block of n tag stages, each at the byte limits.
func stageProbe(n int, nameLen, patternLen int) Governance {
	stages := make([]StageConfig, 0, n)
	for i := 0; i < n; i++ {
		stages = append(stages, StageConfig{
			Name:    strings.Repeat("n", nameLen-1) + string(rune('a'+i)),
			Point:   StageRequest,
			Kind:    KindTag,
			Pattern: strings.Repeat("p", patternLen),
		})
	}
	return Governance{Enabled: true, Stages: stages}
}

// TestStageNameAndPatternAreBoundedToTheRecord is the consequence the bounds
// exist for: both strings are written into the ledger, and a record over
// ledger.MaxRecordBytes is refused at write time — surfacing to a caller as
// "ledger unavailable" in the middle of a request.
func TestStageNameAndPatternAreBoundedToTheRecord(t *testing.T) {
	// Eight tag stages at both limits, plus their "tagged_by:" companions.
	valid, err := stageProbe(8, MaxStageNameBytes, MaxStagePatternBytes).ActiveStages()
	if err != nil {
		t.Fatalf("stages at the limits must load: %v", err)
	}
	tags := make([]string, 0, len(valid)*2)
	for _, stage := range valid {
		tags = append(tags, stage.Pattern, "tagged_by:"+stage.Name)
	}
	record, err := json.Marshal(ledger.Intent{
		Version: ledger.SchemaVersion, ID: strings.Repeat("a", 32), RequestID: strings.Repeat("b", 32),
		Attempt: 1, AtMS: 1796104761518, Token: "local", Model: "m", Upstream: "up", Tags: tags,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(record) > ledger.MaxRecordBytes {
		t.Fatalf("a full set of stages at their limits must fit: %d > %d", len(record), ledger.MaxRecordBytes)
	}
}

// TestStageLimitsAreRefusedAtLoad pins where the bound is enforced: a name or
// label the journal could not store is refused at load, where the operator can
// fix the configuration line, instead of per request.
func TestStageLimitsAreRefusedAtLoad(t *testing.T) {
	_, err := stageProbe(1, MaxStageNameBytes+1, MaxStagePatternBytes).ActiveStages()
	if err == nil || !isGovernanceCode(err, GovernanceLongName) {
		t.Fatalf("a long stage name must be refused as %s: %v", GovernanceLongName, err)
	}
	_, err = stageProbe(1, MaxStageNameBytes, MaxStagePatternBytes+1).ActiveStages()
	if err == nil || !isGovernanceCode(err, GovernanceLongPattern) {
		t.Fatalf("a long tag pattern must be refused as %s: %v", GovernanceLongPattern, err)
	}
	// A deny pattern is matched, never stored, so the tag bound must not apply.
	deny := Governance{Enabled: true, Stages: []StageConfig{
		{Name: "d", Point: StageRequest, Kind: KindDeny, Pattern: strings.Repeat("p", MaxStagePatternBytes+1)},
	}}
	if _, err := deny.ActiveStages(); err != nil {
		t.Fatalf("a deny pattern is not written to the ledger: %v", err)
	}
}

func isGovernanceCode(err error, code string) bool {
	refusal, ok := err.(*GovernanceRefusal)
	return ok && refusal.Code == code
}

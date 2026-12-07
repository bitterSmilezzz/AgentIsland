package config

import (
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// A governance block whose stages cannot run must be refused at validation
// time, not at the first request: validateGovernance is the only place that
// names the offending block, so dropping its error would hide the problem.
func TestGovernanceStagesAreValidated(t *testing.T) {
	// Enabled with two stages sharing a name: the block itself is invalid.
	cfg := Config{SchemaVersion: SchemaVersion, Governance: gateway.Governance{Enabled: true, Stages: []gateway.StageConfig{
		{Name: "same", Point: "request", Kind: "tag", Pattern: "a"},
		{Name: "same", Point: "request", Kind: "tag", Pattern: "b"},
	}}}
	err := Validate(cfg, nil)
	if err == nil {
		t.Fatal("a governance block with a duplicate stage name must be refused")
	}
	if !containsText(err.Error(), "governance.stages") {
		t.Fatalf("the refusal must name the block: %v", err)
	}
}

// The plane is off unless declared: an enabled=false block with declared stages
// must validate cleanly and must report no active stage. A stage that was
// declared but disabled must not run.
func TestDisabledGovernanceKeepsItsStagesOff(t *testing.T) {
	cfg := Config{SchemaVersion: SchemaVersion, Listen: Listen{Host: "127.0.0.1", Port: 8080}, Governance: gateway.Governance{Enabled: false, Stages: []gateway.StageConfig{
		{Name: "off", Point: "request", Kind: "tag", Pattern: "a"},
	}}}
	if err := Validate(cfg, nil); err != nil {
		t.Fatalf("a disabled block must validate: %v", err)
	}
	stages, err := cfg.ActiveGovernance()
	if err != nil {
		t.Fatalf("active stages: %v", err)
	}
	if len(stages) != 0 {
		t.Fatalf("a disabled stage must not run: %+v", stages)
	}
}

// An enabled block reports its stages in declaration order — the order the
// server runs them in — and returning nil there would silently disable every
// stage while looking valid.
func TestEnabledGovernanceReportsStagesInOrder(t *testing.T) {
	cfg := Config{Governance: gateway.Governance{Enabled: true, Stages: []gateway.StageConfig{
		{Name: "first", Point: "request", Kind: "tag", Pattern: "a"},
		{Name: "second", Point: "request", Kind: "tag", Pattern: "b"},
	}}}
	stages, err := cfg.ActiveGovernance()
	if err != nil {
		t.Fatalf("active stages: %v", err)
	}
	if len(stages) != 2 {
		t.Fatalf("both stages must be reported: %+v", stages)
	}
	if stages[0].Name != "first" || stages[1].Name != "second" {
		t.Fatalf("declaration order must be kept: %+v", stages)
	}
}

func containsText(text, want string) bool { return strings.Contains(text, want) }

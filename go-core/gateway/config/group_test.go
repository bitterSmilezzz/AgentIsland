package config

import (
	"strings"
	"testing"
)

// groupConfig builds a minimal valid config with the given groups and tokens.
func groupConfig(groups []Group, tokens []Token) Config {
	cfg := Default()
	cfg.Listen = Listen{Host: "127.0.0.1", Port: 1}
	cfg.Upstreams = []Upstream{{Name: "up", BaseURL: "https://example.test", AuthRef: "ENV:X", Models: []string{"m"}}}
	cfg.Tokens = tokens
	cfg.Routes = []Route{{Model: "m", Strategy: "order", Members: []string{"up"}}}
	cfg.Groups = groups
	return cfg
}

// TestGroupValidationAcceptsALabelOnlyGroup pins that a token may name a
// group that is not declared: before the shared allowance existed the group
// field was only a billing label, and an undeclared group carries no shared
// cap. Refusing it would break configs that used the label for billing alone.
func TestGroupValidationAcceptsALabelOnlyGroup(t *testing.T) {
	cfg := groupConfig([]Group{{Name: "team", Budget: 10}}, []Token{{ID: "t", Hash: "sha256:" + strings.Repeat("0", 64), Group: "label-only"}})
	if err := Validate(cfg, nil); err != nil {
		t.Fatalf("a label-only group must stay legal: %v", err)
	}
}

// TestGroupValidationRejectsDuplicateNames keeps one group from being declared
// twice with two different budgets.
func TestGroupValidationRejectsDuplicateNames(t *testing.T) {
	cfg := groupConfig([]Group{{Name: "team", Budget: 10}, {Name: "team", Budget: 20}}, []Token{{ID: "t", Hash: "sha256:" + strings.Repeat("0", 64), Group: "team"}})
	err := Validate(cfg, nil)
	if err == nil {
		t.Fatal("a duplicate group name must be refused")
	}
	if !strings.Contains(err.Error(), "duplicate group name") {
		t.Fatalf("the refusal must say why: %v", err)
	}
}

// TestGroupWithoutBudgetIsValid keeps a declared group with no allowance
// legal: it names a billing group without capping it.
func TestGroupWithoutBudgetIsValid(t *testing.T) {
	cfg := groupConfig([]Group{{Name: "team"}}, []Token{{ID: "t", Hash: "sha256:" + strings.Repeat("0", 64), Group: "team"}})
	if err := Validate(cfg, nil); err != nil {
		t.Fatalf("a group without a budget is legal: %v", err)
	}
}

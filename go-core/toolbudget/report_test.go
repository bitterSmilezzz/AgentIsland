package toolbudget

import (
	"path/filepath"
	"testing"

	"agentisland.local/core/settings"
)

func rowFor(report Report, id string) Row {
	for _, row := range report.Rows {
		if row.AgentID == id {
			return row
		}
	}
	panic(id)
}

var demoProfiles = []Profile{
	{ID: "claude", Name: "Claude"},
	{ID: "codex", Name: "ChatGPT / Codex"},
}

func TestMissingUsageIsUnavailableNotZero(t *testing.T) {
	cfg := settings.Default()
	cfg.ToolTokenBudgets = map[string]int64{"codex": 1000}
	row := rowFor(Build(cfg, demoProfiles, Usage{}), "codex")
	if row.AgentID != "codex" || row.Used != nil || row.Status != "unavailable" || row.Source != "unavailable" {
		t.Fatalf("row: %+v", row)
	}
	zero := int64(0)
	row = rowFor(Build(cfg, demoProfiles, Usage{"codex": &zero}), "codex")
	if row.Used == nil || *row.Used != 0 || row.Status != "normal" || row.Source != "local" {
		t.Fatalf("zero row: %+v", row)
	}
	cfg.DisabledAgents = []string{"codex"}
	row = rowFor(Build(cfg, demoProfiles, Usage{"codex": &zero}), "codex")
	if row.Used != nil || row.Source != "disabled" {
		t.Fatalf("disabled: %+v", row)
	}
}

func TestSetRoundTripAndStaleRevisionRefused(t *testing.T) {
	dir := t.TempDir()
	store := settings.NewStore(dir)
	_, err := Set(store, demoProfiles, "codex", 1000, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Set(store, demoProfiles, "codex", 3000, 0); err == nil {
		t.Fatal("stale expected accepted")
	}
	cfg := store.Load()
	if cfg.ToolTokenBudgets["codex"] != 1000 {
		t.Fatalf("stored: %+v", cfg.ToolTokenBudgets)
	}
	_, err = Set(store, demoProfiles, "codex", 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	cfg = store.Load()
	if _, ok := cfg.ToolTokenBudgets["codex"]; ok {
		t.Fatal("budget not cleared")
	}
}

func TestWarningsFollowEightyPercentLine(t *testing.T) {
	cfg := settings.Default()
	cfg.ToolTokenBudgets = map[string]int64{"codex": 1000}
	u850 := int64(850)
	row := rowFor(Build(cfg, demoProfiles, Usage{"codex": &u850}), "codex")
	if row.Status != "warning" {
		t.Fatalf("got %s", row.Status)
	}
	u1050 := int64(1050)
	row = rowFor(Build(cfg, demoProfiles, Usage{"codex": &u1050}), "codex")
	if row.Status != "exceeded" {
		t.Fatalf("got %s", row.Status)
	}
}

func TestInvalidInputsDoNotPublish(t *testing.T) {
	dir := t.TempDir()
	store := settings.NewStore(filepath.Join(dir, "settings.json"))
	for _, tc := range []struct {
		id     string
		budget int64
	}{
		{"unknown", 1000},
		{"codex", -1},
		{"codex", maxBudget + 1},
	} {
		if _, err := Set(store, demoProfiles, tc.id, tc.budget, 0); err == nil {
			t.Fatalf("accepted %#v", tc)
		}
	}
	if cfg := store.Load(); len(cfg.ToolTokenBudgets) != 0 {
		t.Fatal("settings mutated")
	}
}

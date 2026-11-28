package layoutstore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRulesDefaultAndValidation(t *testing.T) {
	dir := t.TempDir()
	store := NewRulesStore(filepath.Join(dir, "window-layouts.v1.json"))
	list, err := store.List()
	if err != nil || list.SchemaVersion != 1 || len(list.Items) != 0 {
		t.Fatalf("default: %+v %v", list, err)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil || !strings.Contains(string(data), "\"schema_version\": 1") {
		t.Fatalf("wire shape: %s %v", data, err)
	}
	broken := []byte(`
{"schema_version":1,"revision":0,"items":[{"id":"not-a-uuid","name":"x","tools":[],"template":"grid","gap":0,"screen_preference":"primary"}]}
`)
	if err := validateRules(mustDecodeRules(t, broken)); err == nil {
		t.Fatal("bad id accepted")
	}
	withBadTemplate := []byte(`
{"schema_version":1,"revision":0,"items":[{"id":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","name":"x","tools":[],"template":"random","gap":0,"screen_preference":"primary"}]}
`)
	if err := validateRules(mustDecodeRules(t, withBadTemplate)); err == nil {
		t.Fatal("bad template accepted")
	}
}

func mustDecodeRules(t *testing.T, data []byte) RuleList {
	t.Helper()
	var list RuleList
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	return list
}

func TestRuleRemoveUsesRevision(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "window-layouts.v1.json")
	rule := Rule{
		ID:               "6ba7b810-9dad-11d1-80b4-00c04fd430c8",
		Name:             "左右分屏",
		Tools:            []string{"claude", "codex"},
		Template:         TemplateSideBySide,
		Gap:              12,
		ScreenPreference: ScreenPrimary,
	}
	list := RuleList{SchemaVersion: 1, Revision: 1, Items: []Rule{rule}}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewRulesStore(path)
	if _, err := store.Remove(rule.ID, 0); err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatalf("stale revision accepted: %v", err)
	}
	next, err := store.Remove(rule.ID, 1)
	if err != nil || len(next.Items) != 0 || next.Revision != 2 {
		t.Fatalf("remove: %+v %v", next, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".window-layouts.v1.json")); err == nil {
		t.Fatal("staging file left behind")
	}
}

func TestJournalListAndRevisionGuard(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "window-layout-history.v1.json")
	store := NewJournalStore(path)
	initial, err := store.List()
	if err != nil || len(initial.Items) != 0 || initial.Revision == "" {
		t.Fatalf("empty journal: %+v %v", initial, err)
	}
	record := Record{
		ID:          "6ba7b810-9dad-11d1-80b4-00c04fd430c8",
		CreatedMS:   1_700_000_000_000,
		Phase:       "finished",
		ExecutionID: func() *string { id := "11111111-1111-4111-8111-111111111111"; return &id }(),
		Slots: []Slot{{
			ID:      "9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d",
			AgentID: "claude",
			Before:  Rect{X: 0, Y: 0, Width: 100, Height: 100},
			Target:  Rect{X: 10, Y: 10, Width: 90, Height: 90},
			Outcome: func() *string { outcome := "applied"; return &outcome }(),
		}},
	}
	data, err := json.Marshal(map[string]any{"schema_version": 1, "items": []Record{record}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.List()
	if err != nil || len(loaded.Items) != 1 || loaded.Revision == initial.Revision {
		t.Fatalf("journal: %+v %v", loaded, err)
	}
	if _, err := store.Remove(record.ID, initial.Revision); err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatalf("stale revision accepted: %v", err)
	}
	next, err := store.Remove(record.ID, loaded.Revision)
	if err != nil || len(next.Items) != 0 || next.Revision == loaded.Revision {
		t.Fatalf("remove: %+v %v", next, err)
	}
}

func TestJournalRefusesCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	if err := os.WriteFile(path, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewJournalStore(path).List(); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Fatalf("corrupt file not reported: %v", err)
	}
}

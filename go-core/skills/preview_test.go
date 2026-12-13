package skills

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSkillsPreviewMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/preview.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	root := filepath.Join(os.TempDir(), "agentisland-skills-preview-fixture")
	_ = os.RemoveAll(root)
	defer os.RemoveAll(root)
	home := filepath.Join(root, "home")
	skillDir := filepath.Join(home, ".agents", "skills", "demo-skill")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("# demo"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixed := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(skillFile, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.toml")
	if err := os.WriteFile(configPath, []byte("model = "+"\"gpt-4o\""+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Inspect(configPath, home)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if len(snapshot.Entries) != 1 {
		t.Fatalf("expected one skill, got %d", len(snapshot.Entries))
	}
	preview, err := PreviewToggle(configPath, home, Operation{ID: snapshot.Entries[0].ID, Enabled: false}, snapshot.Revision)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Preview Preview `json:"preview"`
	}{Preview: preview}); err != nil {
		t.Fatal(err)
	}
	// The revision covers each skill's canonical absolute path, so the golden
	// bytes are only reproducible on the machine that recorded them. Assert the
	// wire shape from the golden, then recompute the two path-derived hashes
	// from this run's own inputs: same contract, no machine coupling.
	var golden struct {
		Preview Preview `json:"preview"`
	}
	if err := json.Unmarshal(want, &golden); err != nil {
		t.Fatalf("golden is not valid JSON: %v", err)
	}
	// Linked is not a golden-comparable field: it answers "did this path go through
	// a symlink", which is a property of where the fixture lives. The recorded golden
	// came from a host whose temporary directory sits behind /private, so it says
	// true; the same code on a Linux runner with a plain /tmp says false. Compare it
	// against this run's own resolution, and keep the golden for the rest.
	canonical, err := filepath.EvalSymlinks(skillFile)
	if err != nil {
		t.Fatalf("resolve fixture skill: %v", err)
	}
	if preview.Name != golden.Preview.Name || preview.Before != golden.Preview.Before ||
		preview.After != golden.Preview.After || preview.Linked != (skillFile != canonical) {
		t.Fatalf("preview wire shape differs from golden:\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
	if preview.Revision != snapshot.Revision {
		t.Fatalf("preview must echo the inspected revision: %q != %q", preview.Revision, snapshot.Revision)
	}
	// Differential property instead of recomputing with the production helper:
	// flipping the requested state must change plan_id, while a repeated preview
	// of the same operation must keep it stable.
	again, err := PreviewToggle(configPath, home, Operation{ID: snapshot.Entries[0].ID, Enabled: false}, snapshot.Revision)
	if err != nil {
		t.Fatalf("repeat preview: %v", err)
	}
	if again.PlanID != preview.PlanID {
		t.Fatalf("plan_id must be stable for the same operation: %q != %q", again.PlanID, preview.PlanID)
	}
	// plan_id must also depend on the operation identity, not just the revision.
	// A second skill gives a different operation id under the same revision.
	// (Flipping `enabled` cannot be used here: with no [[skills.config]] entry the
	// skill already counts as enabled, so `true` is the no-op the service rejects.)
	second := filepath.Join(home, ".agents", "skills", "other-skill")
	if err := os.MkdirAll(second, 0o700); err != nil {
		t.Fatal(err)
	}
	otherFile := filepath.Join(second, "SKILL.md")
	if err := os.WriteFile(otherFile, []byte("# other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(otherFile, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	wider, err := Inspect(configPath, home)
	if err != nil {
		t.Fatalf("inspect second skill: %v", err)
	}
	if len(wider.Entries) != 2 {
		t.Fatalf("expected two skills, got %d", len(wider.Entries))
	}
	var otherID string
	for _, entry := range wider.Entries {
		if entry.ID != snapshot.Entries[0].ID {
			otherID = entry.ID
		}
	}
	if otherID == "" {
		t.Fatal("second skill did not appear with its own identity")
	}
	// Same revision, two different operation ids: only the operation can explain
	// a plan_id difference, so dropping operation.ID from the formula turns this
	// comparison equal and fails.
	firstOp, err := PreviewToggle(configPath, home, Operation{ID: snapshot.Entries[0].ID, Enabled: false}, wider.Revision)
	if err != nil {
		t.Fatalf("first-operation preview at the wider revision: %v", err)
	}
	otherOp, err := PreviewToggle(configPath, home, Operation{ID: otherID, Enabled: false}, wider.Revision)
	if err != nil {
		t.Fatalf("other-operation preview: %v", err)
	}
	if otherOp.PlanID == "" {
		t.Fatal("plan_id is empty")
	}
	if firstOp.PlanID == otherOp.PlanID {
		t.Fatalf("plan_id must depend on the operation id, not only the revision: %q", firstOp.PlanID)
	}
}

func TestPreviewToggleRefusesStaleAndUnsupportedRequests(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	skillDir := filepath.Join(home, ".agents", "skills", "demo")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.toml")
	if err := os.WriteFile(configPath, []byte("model = \"m\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Inspect(configPath, home)
	if err != nil {
		t.Fatal(err)
	}
	id := snapshot.Entries[0].ID
	if _, err := PreviewToggle(configPath, home, Operation{ID: "short", Enabled: false}, snapshot.Revision); err == nil || !strings.Contains(err.Error(), "标识") {
		t.Fatalf("short id accepted: %v", err)
	}
	if _, err := PreviewToggle(configPath, home, Operation{ID: id, Enabled: false}, "stale"); err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatalf("stale revision accepted: %v", err)
	}
	// No change: the skill is already enabled by default.
	if _, err := PreviewToggle(configPath, home, Operation{ID: id, Enabled: true}, snapshot.Revision); err == nil || !strings.Contains(err.Error(), "无变化") {
		t.Fatalf("no-op accepted: %v", err)
	}
	unknown := strings.Repeat("a", 64)
	if _, err := PreviewToggle(configPath, home, Operation{ID: unknown, Enabled: false}, snapshot.Revision); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("unknown skill accepted: %v", err)
	}
}

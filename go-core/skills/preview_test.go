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
		t.Skipf("golden missing: %v", err)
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
	if preview.Name != golden.Preview.Name || preview.Before != golden.Preview.Before ||
		preview.After != golden.Preview.After || preview.Linked != golden.Preview.Linked {
		t.Fatalf("preview wire shape differs from golden:\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
	if preview.Revision != snapshot.Revision {
		t.Fatalf("preview must echo the inspected revision: %q != %q", preview.Revision, snapshot.Revision)
	}
	if want := hashString(preview.Revision + "\n" + snapshot.Entries[0].ID + "\n" + boolWord(false)); preview.PlanID != want {
		t.Fatalf("plan_id must derive from revision, operation id and enabled: %q != %q", preview.PlanID, want)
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

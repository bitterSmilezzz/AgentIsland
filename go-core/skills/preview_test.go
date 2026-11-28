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
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("preview differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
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

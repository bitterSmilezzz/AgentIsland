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

func TestSkillsSnapshotMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/snapshot.json")
	if err != nil {
		t.Skipf("golden missing: %v", err)
	}
	root := filepath.Join(os.TempDir(), "agentisland-skills-fixture")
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
	// The modification time is part of the skill identity, so it must match
	// the value the Rust anchor pinned rather than the clock.
	fixed := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(skillFile, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	config := "model = " + "\"gpt-4o\"" + "\n\n[[skills.config]]\npath = " + "\"" + skillFile + "\"" + "\nenabled = false\n"
	configPath := filepath.Join(root, "config.toml")
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := Inspect(configPath, home)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Snapshot Snapshot `json:"snapshot"`
	}{Snapshot: snapshot}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("snapshot differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestInspectRejectsBrokenConfigAndDuplicateEntries(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	configPath := filepath.Join(root, "config.toml")
	if err := os.WriteFile(configPath, []byte("not toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(configPath, home); err == nil {
		t.Fatalf("broken config accepted")
	}
	skillDir := filepath.Join(home, ".agents", "skills", "dup")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	logical := filepath.Join(skillDir, "SKILL.md")
	config := "[[skills.config]]\npath = " + "\"" + logical + "\"" + "\nenabled = true\n\n[[skills.config]]\npath = " + "\"" + logical + "\"" + "\nenabled = false\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(configPath, home); err == nil || !strings.Contains(err.Error(), "路径重复") {
		t.Fatalf("duplicate entries accepted: %v", err)
	}
}

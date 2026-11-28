package skills

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/internal/wirejson"
	"agentisland.local/core/mcp"
	"agentisland.local/core/provider"
)

func TestConfiguredToggleMatchesRustWriteContract(t *testing.T) {
	golden, err := os.ReadFile("testdata/apply.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture [3]json.RawMessage
	if err := json.Unmarshal(golden, &fixture); err != nil {
		t.Fatal(err)
	}
	var before string
	if err := json.Unmarshal(fixture[1], &before); err != nil {
		t.Fatal(err)
	}
	home, file, config, backups := activationFixture(t)
	writeFixture(t, config, strings.ReplaceAll(before, "<HOME>", home))
	operation, plan := disableSkill(t, config, home)
	applied, err := ApplyToggle(config, home, backups, operation, plan.Revision, plan.PlanID, 1_700_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	updated := readFixture(t, config)
	if applied.Revision != provider.ConfigRevision(updated) {
		t.Fatal("receipt revision differs from the stored configuration")
	}
	applied.Revision = "REVISION"
	original := readFixture(t, filepath.Join(backups, applied.BackupName))
	normalize := func(text string) string { return strings.ReplaceAll(text, home, "<HOME>") }
	got, err := wirejson.Encode([]any{applied, normalize(original), normalize(updated)}, "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, golden) {
		t.Fatalf("Rust write contract differs\ngot: %s\nwant: %s", got, golden)
	}
	if readFixture(t, file) != "# sample\n" {
		t.Fatal("activation changed the skill file")
	}
}

func TestApplyToggleRejectsStaleSkillAndKeepsExistingBackup(t *testing.T) {
	home, file, config, backups := activationFixture(t)
	original := "model = 'existing'\n"
	writeFixture(t, config, original)
	op, plan := disableSkill(t, config, home)
	if _, err := ApplyToggle(config, home, backups, op, plan.Revision, "mismatch", 1); err == nil || !strings.Contains(err.Error(), "预览不一致") {
		t.Fatalf("mismatched plan result: %v", err)
	}
	if _, err := os.Stat(backups); !os.IsNotExist(err) {
		t.Fatalf("mismatched plan touched the backup directory: %v", err)
	}
	if err := os.Chtimes(file, time.Unix(1_700_000_001, 0), time.Unix(1_700_000_001, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyToggle(config, home, backups, op, plan.Revision, plan.PlanID, 1); err == nil || !strings.Contains(err.Error(), "Skill 已变化") {
		t.Fatalf("stale skill metadata result: %v", err)
	}
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(backups, "config-1.toml")
	writeFixture(t, backup, "# already exists\n")
	op, plan = disableSkill(t, config, home)
	if _, err := ApplyToggle(config, home, backups, op, plan.Revision, plan.PlanID, 1); err == nil || !strings.Contains(err.Error(), "名称已占用") {
		t.Fatalf("backup collision result: %v", err)
	}
	if readFixture(t, config) != original || readFixture(t, backup) != "# already exists\n" {
		t.Fatal("refused edit changed the config or an existing backup")
	}
}

func TestPreviewToggleRejectsWriteOverLimitAndInlineArray(t *testing.T) {
	home, file, config, _ := activationFixture(t)
	writeFixture(t, config, "#"+strings.Repeat("x", mcp.MaxConfigBytes-2)+"\n")
	snapshot, err := Inspect(config, home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewToggle(config, home, Operation{ID: snapshot.Entries[0].ID, Enabled: false}, snapshot.Revision); err == nil || !strings.Contains(err.Error(), "超过限额") {
		t.Fatalf("oversize output result: %v", err)
	}
	writeFixture(t, config, "[skills]\nconfig = [{path = '"+file+"', enabled = true}]\n")
	if _, err := Inspect(config, home); err == nil || !strings.Contains(err.Error(), "须为 [[skills.config]]") {
		t.Fatalf("inline array result: %v", err)
	}
}

func activationFixture(t *testing.T) (home, file, config, backups string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file = filepath.Join(home, ".agents", "skills", "sample", "SKILL.md")
	config = filepath.Join(home, ".codex", "config.toml")
	backups = filepath.Join(home, "backups")
	for _, dir := range []string{filepath.Dir(file), filepath.Dir(config)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(t, file, "# sample\n")
	stamp := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(file, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	return home, file, config, backups
}

func disableSkill(t *testing.T, config, home string) (Operation, Preview) {
	t.Helper()
	snapshot, err := Inspect(config, home)
	if err != nil || len(snapshot.Entries) != 1 || !snapshot.Entries[0].Enabled {
		t.Fatalf("initial state: %+v %v", snapshot, err)
	}
	op := Operation{ID: snapshot.Entries[0].ID, Enabled: false}
	plan, err := PreviewToggle(config, home, op, snapshot.Revision)
	if err != nil {
		t.Fatal(err)
	}
	return op, plan
}

func readFixture(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFixture(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

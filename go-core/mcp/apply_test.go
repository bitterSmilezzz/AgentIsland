package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/provider"
)

func applyFixture(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	configDir := filepath.Join(root, ".codex")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(configDir, "config.toml")
	if err := os.WriteFile(configPath, []byte("# workspace\nmodel = \"existing\"\n\n[mcp_servers.alpha]\nenabled = true\nurl = \"https://a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	backups := filepath.Join(root, "provider-store", "backups")
	return configPath, backups
}

func TestApplySplicesOnlyManagedSection(t *testing.T) {
	configPath, backups := applyFixture(t)
	text, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	revision := provider.ConfigRevision(string(text))
	operation := Operation{Kind: "save", Replace: true, Name: "alpha", Config: &Draft{
		Name: "alpha", Enabled: false,
		Transport: Transport{Kind: "http", URL: "https://b"},
	}}
	updated, plan, err := patchText(string(text), operation)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Action != "编辑" || plan.Before == nil || plan.Before.Enabled != true {
		t.Fatalf("plan: %+v", plan)
	}
	if !strings.Contains(updated, "https://b") || strings.Contains(updated, "https://a") {
		t.Fatalf("splice missed:\n%s", updated)
	}
	if !strings.Contains(updated, "# workspace") || !strings.Contains(updated, "model = \"existing\"") {
		t.Fatal("unrelated content moved")
	}
	// Commit through the guarded path and verify the file plus backup.
	applied, err := Apply(configPath, backups, operation, revision, plan.PlanID, 1_700_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if !applied.Verified {
		t.Fatalf("not verified: %+v", applied)
	}
	body, err := os.ReadFile(configPath)
	if err != nil || !strings.Contains(string(body), "enabled = false") {
		t.Fatalf("committed config: %q %v", body, err)
	}
	backupBytes, err := os.ReadFile(filepath.Join(backups, applied.BackupName))
	if err != nil || !strings.Contains(string(backupBytes), "https://a") {
		t.Fatalf("backup: %q %v", backupBytes, err)
	}
}

func TestApplyRefusesStalePlanAndIdempotent(t *testing.T) {
	configPath, backups := applyFixture(t)
	text, _ := os.ReadFile(configPath)
	revision := provider.ConfigRevision(string(text))
	operation := Operation{Kind: "set_enabled", Name: "alpha", Enabled: false}
	_, plan, err := patchText(string(text), operation)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(configPath, backups, operation, revision, "wrong", 1_700_000_000_000); err == nil {
		t.Fatal("stale plan accepted")
	}
	applied, err := Apply(configPath, backups, operation, revision, plan.PlanID, 1_700_000_000_001)
	if err != nil || !applied.Verified {
		t.Fatalf("apply: %+v %v", applied, err)
	}
	// Applying the same toggle again: the enabled flag already matches, so the
	// patch is refused as no-change by the commit guard before any write.
	text2, _ := os.ReadFile(configPath)
	revision2 := provider.ConfigRevision(string(text2))
	if _, plan2, planErr := patchText(string(text2), operation); planErr == nil {
		if _, err := Apply(configPath, backups, operation, revision2, plan2.PlanID, 1_700_000_000_002); err == nil || !strings.Contains(err.Error(), "配置无变化") {
			t.Fatalf("no-change apply accepted: %v", err)
		}
	} else {
		t.Fatalf("second patch planning failed: %v", planErr)
	}
}

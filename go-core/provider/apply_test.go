package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func applyFixture(t *testing.T) (target, storeDir, backupDir string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	target = filepath.Join(root, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	storeDir = filepath.Join(root, "providers")
	backupDir = filepath.Join(storeDir, "backups")
	return target, storeDir, backupDir
}

func TestApplyProfileBacksUpAndRecordsTheReceipt(t *testing.T) {
	target, storeDir, backupDir := applyFixture(t)
	original := "model = 'old'\nmodel_provider = 'old'  # keep\n\n[model_providers.fixture]\nname = 'Old'\nbase_url = 'https://old.invalid/v1'\nenv_key = 'OLD'\nwire_api = 'responses'\nrequest_max_retries = 4\n"
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := profileForPlanFixture()
	profile.ReasoningEffort = nil
	if _, err := SaveProfile(storeDir, profile); err != nil {
		t.Fatal(err)
	}
	result, err := ApplyProfile(target, storeDir, profile, ConfigRevision(original), 1_700_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if result.BackupName != "config-1700000000000.toml" || result.RecordWarning != nil {
		t.Fatalf("receipt: %+v", result)
	}
	backup, err := os.ReadFile(filepath.Join(backupDir, result.BackupName))
	if err != nil || string(backup) != original {
		t.Fatalf("backup: %q %v", backup, err)
	}
	want, err := PlanCodexApply(original, profile)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(target); err != nil || string(body) != want {
		t.Fatalf("target: %q %v", body, err)
	}
	stored, err := LastApplied(storeDir)
	if err != nil || stored == nil || stored.Model != profile.Model {
		t.Fatalf("applied record: %+v %v", stored, err)
	}
	// Reapply renders the recorded tier against the new bytes.
	updated := want
	result, err = ReapplyProfile(target, storeDir, ConfigRevision(updated), 1_700_000_000_001)
	if err != nil {
		t.Fatal(err)
	}
	if result.BackupName != "config-1700000000001.toml" {
		t.Fatalf("reapply receipt: %+v", result)
	}
	reapplied, err := os.ReadFile(target)
	if err != nil || string(reapplied) != updated {
		t.Fatalf("reapply changed bytes: %q", reapplied)
	}
}

func TestApplyProfileRefusesStaleRevisionAndForeignTarget(t *testing.T) {
	target, storeDir, backupDir := applyFixture(t)
	original := "model = 'old'\n"
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := profileForPlanFixture()
	profile.ReasoningEffort = nil
	if _, err := ApplyProfile(target, storeDir, profile, "stale", 1); err == nil || !strings.Contains(err.Error(), "未完成") {
		t.Fatalf("stale revision result: %v", err)
	}
	if _, err := os.Stat(backupDir); !os.IsNotExist(err) {
		t.Fatalf("refused switch created backups: %v", err)
	}
	if body, _ := os.ReadFile(target); string(body) != original {
		t.Fatal("refused switch changed the target")
	}
	// Rust wraps every switch failure in one message, so a foreign path and a
	// stale revision are indistinguishable to the caller. Parity keeps that.
	foreign := filepath.Join(t.TempDir(), "config.toml")
	if _, err := ApplyProfile(foreign, storeDir, profile, ConfigRevision(original), 1); err == nil || !strings.Contains(err.Error(), "配置切换未完成") {
		t.Fatalf("foreign target result: %v", err)
	}
	if _, err := os.Stat(foreign); !os.IsNotExist(err) {
		t.Fatalf("foreign target was created: %v", err)
	}
	if _, err := ReapplyProfile(target, storeDir, ConfigRevision(original), 1); err == nil || !strings.Contains(err.Error(), "没有上次应用记录") {
		t.Fatalf("reapply without a record: %v", err)
	}
}

func TestApplyProfileReportsBookkeepingFailureWithoutClaimingAFailedSwitch(t *testing.T) {
	target, storeDir, backupDir := applyFixture(t)
	original := "model = 'old'\n"
	if err := os.WriteFile(target, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := profileForPlanFixture()
	profile.ReasoningEffort = nil
	if err := os.MkdirAll(storeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A directory named applied.json cannot be replaced by the record writer.
	if err := os.MkdirAll(filepath.Join(storeDir, "applied.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	result, err := ApplyProfile(target, storeDir, profile, ConfigRevision(original), 1)
	if err != nil {
		t.Fatal(err)
	}
	if result.RecordWarning == nil || !strings.Contains(*result.RecordWarning, "应用记录未保存") {
		t.Fatalf("record warning: %+v", result)
	}
	want, err := PlanCodexApply(original, profile)
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(target); string(body) != want {
		t.Fatal("configuration publication did not happen")
	}
	if backup, _ := os.ReadFile(filepath.Join(backupDir, result.BackupName)); string(backup) != original {
		t.Fatal("backup holds the wrong bytes")
	}
}

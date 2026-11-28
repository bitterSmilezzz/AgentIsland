package uiassets

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/provider"
	"agentisland.local/core/workspaces"
)

func TestProfileWritesShareTheMCPBackupPolicy(t *testing.T) {
	api := fixtureAPI(t, 0)
	root := t.TempDir()
	api.CodexHome = filepath.Join(root, ".codex")
	api.ProviderDir = filepath.Join(root, "providers")
	api.WorkspacesPath = filepath.Join(root, "workspaces.v1.json")
	profile := provider.CodexProfile{
		ID: "tier", Name: "Fixture tier", Model: "fixture-model", ProviderID: "fixture",
		ProviderName: "Fixture", BaseURL: "https://fixture.invalid/v1", EnvKey: "FIXTURE_KEY", WireAPI: "responses",
	}
	if _, err := provider.SaveProfile(api.ProviderDir, profile); err != nil {
		t.Fatal(err)
	}
	if err := provider.RememberApplied(api.ProviderDir, profile); err != nil {
		t.Fatal(err)
	}
	catalog := workspaces.DefaultCatalog().WithProfiles([]provider.CodexProfile{profile})
	list, err := workspaces.NewStore(api.WorkspacesPath).Save(nil,
		workspaces.Draft{Name: "Fixture workspace", ProfileID: &profile.ID, Tools: []string{}}, 0, catalog)
	if err != nil {
		t.Fatal(err)
	}
	ctx := workspaces.JournalContext{ID: list.Items[0].ID, ExpectedRevision: list.Revision, ProfileID: profile.ID}
	rootConfig := "model = 'old'\n"
	unsupported := rootConfig + "\n[mcp_servers.docs]\ncommand = 'fixture'\nexperimental_environment = 'remote'\n"
	configPath := filepath.Join(api.CodexHome, "config.toml")
	backups := filepath.Join(api.ProviderDir, "backups")
	for _, dir := range []string{api.CodexHome, backups} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(name string, args map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(map[string]any{"cmd": name, "args": args})
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/api/invoke", bytes.NewReader(payload))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	wantFailure := func(response *httptest.ResponseRecorder, message string) {
		t.Helper()
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), message) {
			t.Fatalf("expected policy refusal, got %d %s", response.Code, response.Body.String())
		}
	}
	assertBytes := func(path, expected string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || string(data) != expected {
			t.Fatalf("%s changed or could not be read: %v", filepath.Base(path), err)
		}
	}
	write(configPath, unsupported)
	revision := provider.ConfigRevision(unsupported)
	wantFailure(invoke("provider_apply_profile", map[string]any{
		"id": profile.ID, "revision": revision, "expectedProfile": profile,
	}), "配置切换未完成")
	wantFailure(invoke("provider_reapply", map[string]any{"revision": revision}), "配置切换未完成")
	wantFailure(invoke("workspace_apply_profile", map[string]any{
		"context": ctx, "id": profile.ID, "revision": revision, "expectedProfile": profile,
	}), "配置切换未完成")
	assertBytes(configPath, unsupported)
	if entries, err := os.ReadDir(backups); err != nil || len(entries) != 0 {
		t.Fatalf("apply refusals must not publish backups: %v %v", entries, err)
	}

	// Seed a previously written backup whose contents Rust would refuse to restore.
	// The journal supplies a valid recovery identity, so the request reaches the
	// shared configuration guard before failing.
	write(configPath, rootConfig)
	const backupName = "config-123.toml"
	backupPath := filepath.Join(backups, backupName)
	write(backupPath, unsupported)
	journal := workspaces.NewJournalStore(workspaces.JournalPath(api.WorkspacesPath))
	seed, err := journal.Execute(ctx, nil, 123, func() (provider.ApplyResult, error) {
		return provider.ApplyResult{BackupName: backupName}, nil
	})
	if err != nil || seed.OperationID == nil {
		t.Fatalf("seed recovery record: %+v %v", seed, err)
	}
	ctx.RecoveryOperationID = seed.OperationID
	preview := invoke("provider_preview_backup", map[string]any{"name": backupName})
	var plan provider.BackupPreview
	if preview.Code != http.StatusOK || json.Unmarshal(preview.Body.Bytes(), &plan) != nil || plan.Writable ||
		plan.Revision != provider.ConfigRevision(rootConfig) || plan.BackupRevision != provider.ConfigRevision(unsupported) {
		t.Fatalf("backup preview: %d %s", preview.Code, preview.Body.String())
	}
	restore := map[string]any{"name": backupName, "revision": plan.Revision, "backupRevision": plan.BackupRevision}
	wantFailure(invoke("provider_restore_backup", restore), "未创建新备份")
	restore["context"] = ctx
	wantFailure(invoke("workspace_restore_profile", restore), "未创建新备份")
	assertBytes(configPath, rootConfig)
	assertBytes(backupPath, unsupported)
	if entries, err := os.ReadDir(backups); err != nil || len(entries) != 1 {
		t.Fatalf("restore refusals must not publish backups: %v %v", entries, err)
	}
	if records, err := journal.List(); err != nil || len(records) != 3 || records[0].Phase != "failed" || records[2].Phase != "failed" {
		t.Fatalf("journal must record both failed workspace operations: %v %v", records, err)
	}

	safeBackup := "model = 'restored'\n"
	write(backupPath, safeBackup)
	response := invoke("provider_restore_backup", map[string]any{
		"name": backupName, "revision": plan.Revision, "backupRevision": provider.ConfigRevision(safeBackup),
	})
	if response.Code != http.StatusOK {
		t.Fatalf("restore using UI field name: %d %s", response.Code, response.Body.String())
	}
	assertBytes(configPath, safeBackup)
}

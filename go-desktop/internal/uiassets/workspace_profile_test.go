package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/provider"
	"agentisland.local/core/workspaces"
)

func TestWorkspaceProfileCommandsRecordAndRestore(t *testing.T) {
	api := fixtureAPI(t, 0)
	root := t.TempDir()
	api.CodexHome = filepath.Join(root, ".codex")
	api.ProviderDir = filepath.Join(root, "providers")
	api.WorkspacesPath = filepath.Join(root, "workspaces.v1.json")
	clock := time.Unix(1_700_000_000, 0)
	api.Now = func() time.Time { clock = clock.Add(time.Millisecond); return clock }
	if err := os.MkdirAll(api.CodexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	original := "model = 'old'\nmodel_provider = 'old'\n\n[model_providers.fixture]\nname = 'Old'\nenv_key = 'OLD'\n"
	configPath := filepath.Join(api.CodexHome, "config.toml")
	if err := os.WriteFile(configPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := provider.CodexProfile{
		ID: "tier", Name: "Fixture tier", Model: "fixture-model",
		ProviderID: "fixture", ProviderName: "Fixture",
		BaseURL: "https://fixture.invalid/v1", EnvKey: "FIXTURE_KEY", WireAPI: "responses",
	}
	invoke := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	legacy := profile
	legacy.ID, legacy.Name, legacy.WireAPI = "legacy", "Legacy profile", "chat"
	if err := provider.WriteProfiles(api.ProviderDir, []provider.CodexProfile{profile, legacy}); err != nil {
		t.Fatal(err)
	}
	catalog := invoke("{\"cmd\":\"workspace_catalog\",\"args\":{}}")
	var options workspaces.Catalog
	if catalog.Code != http.StatusOK || json.Unmarshal(catalog.Body.Bytes(), &options) != nil ||
		len(options.Profiles) != 2 || options.Profiles[0].ID != profile.ID || !options.Profiles[0].Supported || options.Profiles[1].Supported {
		t.Fatalf("workspace catalog: %d %s", catalog.Code, catalog.Body.String())
	}
	draft := workspaces.Draft{Name: "Fixture workspace", ProfileID: &profile.ID, Tools: []string{}}
	savePayload, err := json.Marshal(map[string]any{
		"cmd": "workspace_save", "args": map[string]any{"draft": draft, "expectedRevision": 0},
	})
	if err != nil {
		t.Fatal(err)
	}
	saved := invoke(string(savePayload))
	var list workspaces.List
	if saved.Code != http.StatusOK || json.Unmarshal(saved.Body.Bytes(), &list) != nil || len(list.Items) != 1 {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	workspaceID := list.Items[0].ID
	previewPayload, err := json.Marshal(map[string]any{
		"cmd": "workspace_preview", "args": map[string]any{"id": workspaceID, "expectedRevision": list.Revision},
	})
	if err != nil {
		t.Fatal(err)
	}
	preview := invoke(string(previewPayload))
	var plan workspaces.Preview
	if preview.Code != http.StatusOK || json.Unmarshal(preview.Body.Bytes(), &plan) != nil ||
		len(plan.Steps) != 1 || !plan.Steps[0].Available || plan.Steps[0].TargetID != profile.ID {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	context := map[string]any{
		"id": workspaceID, "expected_revision": list.Revision,
		"profile_id": "tier", "recovery_operation_id": nil,
	}
	applyPayload, err := json.Marshal(map[string]any{
		"cmd": "workspace_apply_profile",
		"args": map[string]any{
			"context": context, "id": "tier",
			"revision": provider.ConfigRevision(original), "expectedProfile": profile,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	applied := invoke(string(applyPayload))
	if applied.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", applied.Code, applied.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(applied.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	operationID, _ := result["operation_id"].(string)
	backupName, _ := result["backup_name"].(string)
	if len(operationID) != 36 || !strings.HasPrefix(backupName, "config-") {
		t.Fatalf("receipt: %+v", result)
	}
	if _, ok := result["limitations"]; !ok {
		t.Fatal("receipt lost the limitations")
	}
	journal, err := workspaces.ReadJournal(workspaces.JournalPath(api.WorkspacesPath))
	if err != nil || len(journal) != 1 || journal[0].Phase != "applied" || journal[0].BackupName == nil {
		t.Fatalf("journal: %+v %v", journal, err)
	}
	want, err := provider.PlanCodexApply(original, profile)
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := os.ReadFile(configPath); string(body) != want {
		t.Fatalf("target after apply: %q", body)
	}
	restoreContext := context
	restoreContext["recovery_operation_id"] = operationID
	restorePayload, err := json.Marshal(map[string]any{
		"cmd": "workspace_restore_profile",
		"args": map[string]any{
			"context": restoreContext, "name": backupName,
			"revision": provider.ConfigRevision(want), "backupRevision": provider.ConfigRevision(original),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	restored := invoke(string(restorePayload))
	if restored.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", restored.Code, restored.Body.String())
	}
	if body, _ := os.ReadFile(configPath); string(body) != original {
		t.Fatalf("restore did not rewind bytes: %q", body)
	}
	journal, err = workspaces.ReadJournal(workspaces.JournalPath(api.WorkspacesPath))
	if err != nil || len(journal) != 2 || journal[1].Phase != "restored" || journal[1].RecoveryOf == nil {
		t.Fatalf("restore journal: %+v %v", journal, err)
	}
	// A stale workspace revision is refused before any write.
	staleContext := context
	staleContext["expected_revision"] = 2
	stalePayload, err := json.Marshal(map[string]any{
		"cmd": "workspace_apply_profile",
		"args": map[string]any{
			"context": staleContext, "id": "tier",
			"revision": provider.ConfigRevision(original), "expectedProfile": profile,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if stale := invoke(string(stalePayload)); stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "重新核对") {
		t.Fatalf("stale context: %d %s", stale.Code, stale.Body.String())
	}
}

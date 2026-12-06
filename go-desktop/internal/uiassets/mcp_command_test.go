package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/mcp"
	"agentisland.local/core/provider"
)

func TestMCPBridgeRequiresMatchingPreviewBeforeWriting(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.CodexHome = filepath.Join(t.TempDir(), ".codex")
	api.ProviderDir = t.TempDir()
	t.Setenv("CODEX_HOME", api.CodexHome)
	configPath := filepath.Join(api.CodexHome, "config.toml")
	backups := filepath.Join(api.ProviderDir, "backups")
	for _, dir := range []string{api.CodexHome, backups} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const original = "# fixture\nmodel = 'existing'\n\n[mcp_servers.docs]\nenabled = true\nurl = 'https://example.invalid/mcp'\n"
	if err := os.WriteFile(configPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	const operation = `{"kind":"set_enabled","name":"docs","enabled":false}`
	revision := provider.ConfigRevision(original)
	handler := Handler(api)
	invoke := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(`{"cmd":"`+command+`","args":`+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	assertNoWrite := func(t *testing.T) {
		t.Helper()
		body, err := os.ReadFile(configPath)
		if err != nil || string(body) != original {
			t.Fatalf("config changed before a confirmed write: %v", err)
		}
		if entries, err := os.ReadDir(backups); err != nil || len(entries) != 0 {
			t.Fatalf("backup directory changed before a confirmed write: %v %v", entries, err)
		}
	}
	preview := invoke("mcp_preview", `{"operation":`+operation+`,"revision":"`+revision+`"}`)
	var plan mcp.Preview
	if preview.Code != http.StatusOK || json.Unmarshal(preview.Body.Bytes(), &plan) != nil ||
		plan.Revision != revision || plan.PlanID == "" || plan.After == nil || plan.After.Enabled {
		t.Fatalf("preview did not bind the requested change: %d %s", preview.Code, preview.Body.String())
	}
	assertNoWrite(t)

	applyArgs := func(revision, planID string) string {
		return `{"operation":` + operation + `,"revision":"` + revision + `","planId":"` + planID + `"}`
	}
	for _, tc := range []struct {
		name, args, message string
		status              int
		missing             *string
	}{
		{"missing home", applyArgs(revision, plan.PlanID), "capability inventory is not configured", http.StatusServiceUnavailable, &api.CodexHome},
		{"missing backup store", applyArgs(revision, plan.PlanID), "provider store is not configured", http.StatusServiceUnavailable, &api.ProviderDir},
		{"malformed arguments", "[]", "invalid apply arguments", http.StatusBadRequest, nil},
		{"malformed operation", `{"operation":{"kind":"set_enabled","name":"docs"}}`, "MCP 启停参数不完整或不受支持", http.StatusBadRequest, nil},
		{"stale revision", applyArgs("older-revision", plan.PlanID), "配置已变化", http.StatusBadRequest, nil},
		{"stale plan", applyArgs(revision, "different-plan"), "预览与当前操作不一致", http.StatusBadRequest, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.missing != nil {
				original := *tc.missing
				*tc.missing = ""
				defer func() { *tc.missing = original }()
			}
			response := invoke("mcp_apply", tc.args)
			if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.message) {
				t.Fatalf("expected %d with %q, got %d %s", tc.status, tc.message, response.Code, response.Body.String())
			}
			assertNoWrite(t)
		})
	}

	response := invoke("mcp_apply", applyArgs(plan.Revision, plan.PlanID))
	var applied mcp.Applied
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &applied) != nil ||
		!applied.Verified || applied.BackupName == "" {
		t.Fatalf("confirmed write did not return a verified receipt: %d %s", response.Code, response.Body.String())
	}
	body, err := os.ReadFile(configPath)
	if err != nil || applied.Revision != provider.ConfigRevision(string(body)) ||
		!strings.Contains(string(body), "enabled = false") || !strings.Contains(string(body), "model = 'existing'") {
		t.Fatalf("confirmed write did not preserve the model and disable the MCP entry: %v", err)
	}
	backup, err := os.ReadFile(filepath.Join(backups, applied.BackupName))
	if err != nil || string(backup) != original {
		t.Fatalf("backup did not preserve the original bytes: %v", err)
	}
}

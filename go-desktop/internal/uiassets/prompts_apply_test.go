package uiassets

import (
	"agentisland.local/core/prompts"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPromptApplyCommandsMatchRustSemantics(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	root := t.TempDir()
	api := fixtureAPI(t, 0)
	api.PromptsLibrary = filepath.Join(root, "prompts.v1.json")
	api.AgentHome = root
	library, err := json.Marshal(prompts.List{SchemaVersion: 1, Revision: 1, Items: []prompts.Prompt{{ID: "11111111-1111-4111-8111-111111111111", Draft: prompts.Draft{Name: "Review", Body: "# Review\nExplain risks and test results.\n"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(api.PromptsLibrary, library, 0o600); err != nil {
		t.Fatal(err)
	}
	invoke := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	preview := invoke(`{"cmd":"prompt_preview","args":{"target":"codex","id":"11111111-1111-4111-8111-111111111111","expectedRevision":1}}`)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	var plan struct {
		PlanID string `json:"plan_id"`
		Scope  string `json:"scope"`
		Before string `json:"before"`
		After  string `json:"after"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if plan.Before != "" || !strings.Contains(plan.After, "Explain risks") || !strings.Contains(plan.Scope, "Codex") {
		t.Fatalf("plan: %+v", plan)
	}
	// Wrong plan id refused.
	if got := invoke(`{"cmd":"prompt_apply","args":{"target":"codex","id":"11111111-1111-4111-8111-111111111111","expectedRevision":1,"planId":"stale"}}`); got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "重新预览") {
		t.Fatalf("stale plan: %d %s", got.Code, got.Body.String())
	}
	applyArgs, err := json.Marshal(map[string]any{"cmd": "prompt_apply", "args": map[string]any{
		"target": "codex", "id": "11111111-1111-4111-8111-111111111111",
		"expectedRevision": 1, "planId": plan.PlanID}})
	if err != nil {
		t.Fatal(err)
	}
	applied := invoke(string(applyArgs))
	if applied.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", applied.Code, applied.Body.String())
	}
	var result struct {
		BackupName string `json:"backup_name"`
		Verified   bool   `json:"verified"`
	}
	if err := json.Unmarshal(applied.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Verified || !strings.HasPrefix(result.BackupName, "instructions-") {
		t.Fatalf("result: %+v", result)
	}
	body, err := os.ReadFile(filepath.Join(root, ".codex", "AGENTS.md"))
	if err != nil || !strings.Contains(string(body), "Explain risks") {
		t.Fatalf("target body: %q %v", body, err)
	}
	restorePreview := invoke(`{"cmd":"prompt_preview_restore","args":{"target":"codex","name":"` + result.BackupName + `"}}`)
	if restorePreview.Code != http.StatusOK {
		t.Fatalf("restore preview: %d %s", restorePreview.Code, restorePreview.Body.String())
	}
	var restorePlan struct {
		PlanID string `json:"plan_id"`
		Before string `json:"before"`
		After  string `json:"after"`
	}
	if err := json.Unmarshal(restorePreview.Body.Bytes(), &restorePlan); err != nil {
		t.Fatal(err)
	}
	if restorePlan.Before == "" || restorePlan.After != "" {
		t.Fatalf("restore plan: %+v", restorePlan)
	}
	restoreArgs, err := json.Marshal(map[string]any{"cmd": "prompt_restore", "args": map[string]any{
		"target": "codex", "name": result.BackupName, "planId": restorePlan.PlanID}})
	if err != nil {
		t.Fatal(err)
	}
	restored := invoke(string(restoreArgs))
	if restored.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", restored.Code, restored.Body.String())
	}
	body, err = os.ReadFile(filepath.Join(root, ".codex", "AGENTS.md"))
	if err != nil || len(body) != 0 {
		t.Fatalf("restored body: %q %v", body, err)
	}
}

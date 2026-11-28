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
)

func TestProviderApplyCommandsSwitchAndReapply(t *testing.T) {
	api := fixtureAPI(t, 0)
	root := t.TempDir()
	api.CodexHome = filepath.Join(root, ".codex")
	api.ProviderDir = filepath.Join(root, "providers")
	// Distinct millisecond stamps: a same-name backup is refused rather than
	// overwritten, exactly like Rust.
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
	if _, err := provider.SaveProfile(api.ProviderDir, profile); err != nil {
		t.Fatal(err)
	}
	invoke := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	revision := provider.ConfigRevision(original)
	payload, err := json.Marshal(map[string]any{
		"cmd":  "provider_apply_profile",
		"args": map[string]any{"id": "tier", "revision": revision, "expectedProfile": profile},
	})
	if err != nil {
		t.Fatal(err)
	}
	applied := invoke(string(payload))
	if applied.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", applied.Code, applied.Body.String())
	}
	var result provider.ApplyResult
	if err := json.Unmarshal(applied.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.BackupName, "config-") || result.RecordWarning != nil {
		t.Fatalf("receipt: %+v", result)
	}
	want, err := provider.PlanCodexApply(original, profile)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := os.ReadFile(configPath); err != nil || string(body) != want {
		t.Fatalf("target: %q %v", body, err)
	}
	// A tier edited elsewhere is refused before any byte moves.
	changed := profile
	changed.Model = "other-model"
	stalePayload, err := json.Marshal(map[string]any{
		"cmd":  "provider_apply_profile",
		"args": map[string]any{"id": "tier", "revision": want, "expectedProfile": changed},
	})
	if err != nil {
		t.Fatal(err)
	}
	if stale := invoke(string(stalePayload)); stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "刷新") {
		t.Fatalf("stale profile: %d %s", stale.Code, stale.Body.String())
	}
	reapplyPayload, err := json.Marshal(map[string]any{
		"cmd": "provider_reapply", "args": map[string]any{"revision": provider.ConfigRevision(want)},
	})
	if err != nil {
		t.Fatal(err)
	}
	reapplied := invoke(string(reapplyPayload))
	if reapplied.Code != http.StatusOK {
		t.Fatalf("reapply: %d %s", reapplied.Code, reapplied.Body.String())
	}
	if body, err := os.ReadFile(configPath); err != nil || string(body) != want {
		t.Fatal("reapply changed the rendered configuration")
	}
	unknownPayload, err := json.Marshal(map[string]any{"cmd": "provider_reapply", "args": map[string]any{"revision": revision}})
	if err != nil {
		t.Fatal(err)
	}
	if stale := invoke(string(unknownPayload)); stale.Code != http.StatusBadRequest {
		t.Fatalf("stale reapply: %d %s", stale.Code, stale.Body.String())
	}
}

package provider

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/status.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.toml")
	config := "model = " + `"gpt-4o-mini"` + "\n" +
		"model_provider = " + `"openrouter"` + "\n" +
		"model_reasoning_effort = " + `"medium"` + "\n\n" +
		"[model_providers.openrouter]\n" +
		"name = " + `"OpenRouter"` + "\n" +
		"base_url = " + `"https://openrouter.ai/api/v1"` + "\n" +
		"env_key = " + `"OPENROUTER_API_KEY"` + "\n" +
		"wire_api = " + `"responses"` + "\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	active := CodexProfile{
		ID: "openrouter", Name: "openrouter", Model: "gpt-4o-mini",
		ProviderID: "openrouter", ProviderName: "openrouter",
		BaseURL: "https://openrouter.ai/api/v1", EnvKey: "OPENROUTER_API_KEY", WireAPI: "responses",
	}
	other := CodexProfile{
		ID: "local", Name: "local", Model: "llama-3.1-70b",
		ProviderID: "local", ProviderName: "local",
		BaseURL: "http://127.0.0.1:8080/v1", EnvKey: "OPENROUTER_API_KEY", WireAPI: "responses",
	}
	stale := active
	stale.ID = "stale"
	stale.Name = "stale"
	stale.Model = "old-model"
	applied, err := json.MarshalIndent(stale, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "applied.json"), applied, 0o600); err != nil {
		t.Fatal(err)
	}
	got := InspectCodexConfig(&configPath, []CodexProfile{other, active}, dir)
	// config_path is environment specific: both sides report their own path,
	// so the comparison normalizes that one field to the fixture path.
	var document struct {
		Status json.RawMessage `json:"status"`
	}
	if err := json.Unmarshal(want, &document); err != nil {
		t.Fatalf("golden does not decode: %v", err)
	}
	var golden Status
	if err := json.Unmarshal(document.Status, &golden); err != nil {
		t.Fatalf("golden status does not decode: %v", err)
	}
	golden.ConfigPath = &configPath
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Status Status `json:"status"`
	}{Status: golden}); err != nil {
		t.Fatal(err)
	}
	var gotBuffer bytes.Buffer
	gotEncoder := json.NewEncoder(&gotBuffer)
	gotEncoder.SetEscapeHTML(false)
	gotEncoder.SetIndent("", "  ")
	if err := gotEncoder.Encode(struct {
		Status Status `json:"status"`
	}{Status: got}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(gotBuffer.String()) != strings.TrimSpace(buffer.String()) {
		t.Fatalf("status differs\n--- got ---\n%s\n--- want ---\n%s", gotBuffer.String(), buffer.String())
	}
}

func TestStatusReportsUnreadableConfigAndReadOnlyPrivateFields(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.toml")
	got := InspectCodexConfig(&missing, nil, t.TempDir())
	if got.ConfigError == nil || !strings.Contains(*got.ConfigError, "读不到") {
		t.Fatalf("missing config: %+v", got.ConfigError)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	private := "model = " + `"m"` + "\nmodel_provider = " + `"p"` + "\n[model_providers.p]\nbase_url = " + `"https://x.invalid"` + "\nenv_key = " + `"K"` + "\nhttp_headers = { Authorization = " + `"Bearer x"` + " }\n"
	if err := os.WriteFile(path, []byte(private), 0o600); err != nil {
		t.Fatal(err)
	}
	readOnly := InspectCodexConfig(&path, nil, dir)
	if readOnly.Revision != nil || readOnly.ConfigError == nil || !strings.Contains(*readOnly.ConfigError, "只读") {
		t.Fatalf("private fields: %+v", readOnly)
	}
}

package provider

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileListMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/list.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	dir := t.TempDir()
	profiles := []CodexProfile{
		{
			ID: "openrouter", Name: "  OpenRouter  ", Model: "openai/gpt-4o-mini",
			ProviderID: "openrouter", ProviderName: "OpenRouter",
			BaseURL: "https://openrouter.ai/api/v1", EnvKey: "OPENROUTER_API_KEY",
			WireAPI: "responses", ReasoningEffort: strPtr(""),
		},
		{
			ID: "local", Name: "Local", Model: "llama-3.1-70b",
			ProviderID: "local", ProviderName: "Local",
			BaseURL: "http://127.0.0.1:8080/v1", EnvKey: "LOCAL_KEY",
			WireAPI: "chat", CatalogID: strPtr("display/id:1"), ReasoningEffort: strPtr("high"),
		},
	}
	encoded, err := json.MarshalIndent(profiles, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	backups := filepath.Join(dir, "backups")
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"config-2000.toml": "a", "config-1000.toml": "bb", "notes.txt": "ignore me"} {
		if err := os.WriteFile(filepath.Join(backups, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := ListChecked(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	backupList, err := ListBackups(backups)
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Profiles []CodexProfile `json:"profiles"`
		Backups  []BackupInfo   `json:"backups"`
	}{Profiles: listed, Backups: backupList}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("list differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestProfileValidationRefusesCredentialShapes(t *testing.T) {
	base := func() CodexProfile {
		return CodexProfile{
			ID: "p", Name: "P", Model: "model-x", ProviderID: "p", ProviderName: "P",
			BaseURL: "https://example.invalid/v1", EnvKey: "KEY", WireAPI: "responses",
		}
	}
	for name, mutate := range map[string]func(*CodexProfile){
		"empty id":             func(p *CodexProfile) { p.ID = "  " },
		"lowercase env key":    func(p *CodexProfile) { p.EnvKey = "lower" },
		"secret in model":      func(p *CodexProfile) { p.Model = "sk-" + "abcdefghijklmnop" },
		"query in base url":    func(p *CodexProfile) { p.BaseURL = "https://example.invalid/v1?key=1" },
		"userinfo in base url": func(p *CodexProfile) { p.BaseURL = "https://user:pass@example.invalid/v1" },
		"bad reasoning":        func(p *CodexProfile) { p.ReasoningEffort = strPtr("ultra") },
		"bad wire api":         func(p *CodexProfile) { p.WireAPI = "grpc" },
		"control char":         func(p *CodexProfile) { p.Name = "bad\x00name" },
	} {
		profile := base()
		mutate(&profile)
		if _, err := profile.Normalized(); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	profile := base()
	profile.ReasoningEffort = strPtr("")
	profile.CatalogID = strPtr("")
	profile.Name = "  P  "
	normalized, err := profile.Normalized()
	if err != nil || normalized.ReasoningEffort != nil || normalized.CatalogID != nil || normalized.Name != "P" {
		t.Fatalf("normalization: %+v %v", normalized, err)
	}
}

func TestBackupNamesOnlyAcceptOwnedFiles(t *testing.T) {
	for name, want := range map[string]bool{"config-123.toml": true, "config-.toml": false, "config-abc.toml": false, "notes.txt": false, "config-1.toml.bak": false} {
		if _, ok := ParseBackupName(name); ok != want {
			t.Fatalf("%s -> %v, want %v", name, ok, want)
		}
	}
}

func strPtr(value string) *string { return &value }

package provider

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileMutationsMatchTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/mutations.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	var golden struct {
		Saved       CodexProfile   `json:"saved"`
		File        string         `json:"file"`
		AfterDelete []CodexProfile `json:"after_delete"`
	}
	if err := json.Unmarshal(want, &golden); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	seed := `[{"id":"old","name":"Old","model":"m0","provider_id":"p0","provider_name":"P0","base_url":"http://127.0.0.1:1/v1","env_key":"K","wire_api":"responses"}]`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	candidate := CodexProfile{
		ID: "new", Name: "  ", Model: "  gpt-4o-mini  ",
		ProviderID: "openrouter", ProviderName: "  OpenRouter  ",
		BaseURL: "  https://openrouter.ai/api/v1/  ", EnvKey: "OPENROUTER_API_KEY", WireAPI: "responses",
	}
	saved, err := SaveProfile(dir, candidate)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteProfile(dir, "old"); err != nil {
		t.Fatal(err)
	}
	afterDelete, err := ListChecked(filepath.Join(dir, "profiles.json"))
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Saved       CodexProfile   `json:"saved"`
		File        string         `json:"file"`
		AfterDelete []CodexProfile `json:"after_delete"`
	}{Saved: saved, File: string(stored), AfterDelete: afterDelete}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("mutations differ\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestSaveProfileRefusesLegacyAndCorruptStore(t *testing.T) {
	dir := t.TempDir()
	legacy := CodexProfile{
		ID: "legacy", Name: "Legacy", Model: "m", ProviderID: "p", ProviderName: "P",
		BaseURL: "http://127.0.0.1:1/v1", EnvKey: "K", WireAPI: "chat",
	}
	if _, err := SaveProfile(dir, legacy); err == nil || !strings.Contains(err.Error(), "Responses") {
		t.Fatalf("legacy tier accepted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "profiles.json")); !os.IsNotExist(err) {
		t.Fatalf("legacy save created a file: %v", err)
	}
	broken := filepath.Join(dir, "profiles.json")
	if err := os.WriteFile(broken, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	valid := legacy
	valid.WireAPI = "responses"
	if _, err := SaveProfile(dir, valid); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Fatalf("corrupt store overwritten: %v", err)
	}
	unchanged, err := os.ReadFile(broken)
	if err != nil || string(unchanged) != "{not json" {
		t.Fatalf("corrupt bytes changed: %q %v", unchanged, err)
	}
}

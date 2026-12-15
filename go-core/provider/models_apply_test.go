package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeProfilesFile(t *testing.T, dir string, list []CodexProfile) {
	t.Helper()
	encoded, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), encoded, 0o600); err != nil {
		t.Fatal(err)
	}
}

func applyProfileFixture() []CodexProfile {
	return []CodexProfile{
		{ID: "openrouter", Name: "OpenRouter", Model: "openai/gpt-4o-mini", ProviderID: "openrouter", ProviderName: "OpenRouter",
			BaseURL: "https://openrouter.ai/api/v1", EnvKey: "OPENROUTER_API_KEY", WireAPI: "responses"},
		{ID: "local", Name: "Local", Model: "llama-3.1-70b", ProviderID: "local", ProviderName: "Local",
			BaseURL: "http://127.0.0.1:8080/v1", EnvKey: "LOCAL_KEY", WireAPI: "chat", ReasoningEffort: strPtr("high")},
	}
}

// ProfileForApply is the read the three desktop apply/preview commands do right
// before they write: the stored tier must still equal the one the UI is
// holding, otherwise a concurrent edit is applied to a target the user never
// saw. The happy path must return the stored profile, not the caller's copy.
func TestProfileForApplyReturnsTheStoredTierOnAMatch(t *testing.T) {
	dir := t.TempDir()
	list := applyProfileFixture()
	writeProfilesFile(t, dir, list)
	got, err := ProfileForApply(dir, "openrouter", list[0])
	if err != nil {
		t.Fatalf("an unchanged tier must be returned: %v", err)
	}
	if got.ID != "openrouter" || got.Model != "openai/gpt-4o-mini" || got.BaseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("the stored profile must survive: %+v", got)
	}
	// The caller's copy and the stored value only agree because the expected
	// matches; a caller holding the *other* tier must be refused.
	if _, err := ProfileForApply(dir, "openrouter", list[1]); err == nil {
		t.Fatal("a tier that is not the one held by the UI must be refused")
	}
}

// A concurrent edit (here: the model in the file differs from the one the UI
// still shows) must fail the apply read instead of silently applying to the
// new target.
func TestProfileForApplyRefusesAfterAConcurrentEdit(t *testing.T) {
	dir := t.TempDir()
	list := applyProfileFixture()
	writeProfilesFile(t, dir, list)
	expected := list[0]
	// Simulate "another window saved a different model for the same id".
	changed := list
	changed[0].Model = "anthropic/claude-3-haiku"
	writeProfilesFile(t, dir, changed)
	if _, err := ProfileForApply(dir, "openrouter", expected); err == nil {
		t.Fatal("a concurrent edit must invalidate the held tier")
	} else if !strings.Contains(err.Error(), "已被其他窗口修改") {
		t.Fatalf("the refusal must say the tier changed: %v", err)
	}
}

// An id the file no longer has is a refusal, not an empty profile the caller
// would then apply.
func TestProfileForApplyRefusesAMissingTier(t *testing.T) {
	dir := t.TempDir()
	writeProfilesFile(t, dir, applyProfileFixture())
	if _, err := ProfileForApply(dir, "gone", applyProfileFixture()[0]); err == nil {
		t.Fatal("a tier that is not in the file must be refused")
	}
	// A missing file is "no tiers", so the same id is refused on it too.
	if _, err := ProfileForApply(t.TempDir(), "openrouter", applyProfileFixture()[0]); err == nil {
		t.Fatal("an absent profiles.json has no tier to return")
	}
}

// Both sides are Normalized before comparison: an empty ReasoningEffort means
// the same as absent, so a caller holding the empty string still matches a
// stored nil (and vice versa). This is the normalization the guard depends on;
// without it the empty-string spelling would look like a concurrent edit.
// The directory may arrive with a trailing separator (the desktop passes a
// configured path, and users type both spellings). The lookup must find
// profiles.json either way — a missing file is "no tiers", which would turn a
// healthy apply into a refusal.
func TestProfileForApplyAcceptsADirectoryWithATrailingSlash(t *testing.T) {
	dir := t.TempDir()
	writeProfilesFile(t, dir, applyProfileFixture())
	got, err := ProfileForApply(dir+string(os.PathSeparator), "openrouter", applyProfileFixture()[0])
	if err != nil {
		t.Fatalf("a trailing separator must not hide profiles.json: %v", err)
	}
	if got.ID != "openrouter" {
		t.Fatalf("wrong tier: %+v", got)
	}
}

func TestProfileForApplyComparesNormalizedProfiles(t *testing.T) {
	dir := t.TempDir()
	stored := applyProfileFixture()
	stored[0].ReasoningEffort = nil
	writeProfilesFile(t, dir, stored)
	expected := stored[0]
	expected.ReasoningEffort = strPtr("")
	if _, err := ProfileForApply(dir, "openrouter", expected); err != nil {
		t.Fatalf("an empty ReasoningEffort must equal an absent one: %v", err)
	}
}

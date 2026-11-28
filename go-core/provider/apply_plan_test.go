package provider

import (
	"encoding/json"
	"os"
	"testing"
)

func profileForPlanFixture() CodexProfile {
	effort := "high"
	return CodexProfile{
		ID: "tier", Name: "Fixture tier", Model: "fixture-model",
		ProviderID: "fixture", ProviderName: "Fixture",
		BaseURL: "https://fixture.invalid/v1", EnvKey: "FIXTURE_KEY", WireAPI: "responses",
		ReasoningEffort: &effort,
	}
}

func TestPlanCodexApplyMatchesRust(t *testing.T) {
	data, err := os.ReadFile("testdata/apply.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name, Source, Updated string
		Error                 *string
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	base := profileForPlanFixture()
	base.ReasoningEffort = nil
	chat := base
	chat.WireAPI = "chat"
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			profile := base
			if fixture.Name == "effort" {
				profile = profileForPlanFixture()
			}
			if fixture.Name == "legacy" {
				profile = chat
			}
			updated, err := PlanCodexApply(fixture.Source, profile)
			if fixture.Error != nil {
				if err == nil || err.Error() != *fixture.Error {
					t.Fatalf("error mismatch: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			if updated != fixture.Updated {
				t.Fatalf("updated differs\ngot:  %q\nwant: %q", updated, fixture.Updated)
			}
		})
	}
}

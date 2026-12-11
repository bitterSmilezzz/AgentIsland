package provider

import (
	"strconv"
	"strings"
	"testing"
)

// GW-02: catalog_id is a display name, and only "model" decides what upstream
// receives.
//
// The interface has promised this since the field was added ("仅用于显示，写入用
// 上面的模型 ID"), but nothing pinned it: CatalogID is validated, normalised and
// round-tripped, and it appears in no other production path. A change that wired
// it into the plan -- letting it override Model, or writing it as the root model
// when present -- would pass every existing test and silently change which model
// the user's Codex talks to.
//
// The rule is asserted at the plan layer rather than by grepping source: the plan
// output is what gets written, so the claim is about the bytes that leave this
// package.

const catalogScopeSource = `model = "old-model"
model_provider = "old"

[model_providers.fixture]
name = "Fixture"
base_url = "https://old.invalid/v1"
env_key = "OLD_KEY"
wire_api = "responses"
`

func TestCatalogIDNeverReachesTheWrittenConfiguration(t *testing.T) {
	profile := profileForPlanFixture()
	// A catalog id that differs from the model in every way a naive implementation
	// would notice: different spelling, and it appears nowhere else in the fixture.
	catalog := "display-only-id"
	profile.CatalogID = &catalog
	updated, err := PlanCodexApply(catalogScopeSource, profile)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if strings.Contains(updated, catalog) {
		t.Fatalf("catalog_id leaked into the configuration:\n%s", updated)
	}
	if !strings.Contains(updated, strconv.Quote(profile.Model)) {
		t.Fatalf("the model the client asked for must be what is written:\n%s", updated)
	}
	// Clearing it changes nothing: it was never an input to the plan.
	profile.CatalogID = nil
	without, err := PlanCodexApply(catalogScopeSource, profile)
	if err != nil {
		t.Fatalf("plan without catalog: %v", err)
	}
	if without != updated {
		t.Fatalf("catalog_id changed the written bytes:\nwith:    %q\nwithout: %q", updated, without)
	}
}

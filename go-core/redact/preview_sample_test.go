package redact

import (
	"strings"
	"testing"
)

// The switch is the whole contract of the settings preview: when redaction is
// off, nothing is rewritten and every declared category must be reported as
// staying in clear. Turning the gate off kept the package green before.
func TestPreviewSampleHonoursTheSwitch(t *testing.T) {
	policies := DefaultPolicies()
	for kind := range policies {
		policies[kind] = PolicyPseudonym
	}
	sample := "mail me at someone@example.test"

	off := PreviewSample(sample, policies, false)
	if off.Text != sample {
		t.Fatalf("with redaction off the text must be untouched: %q", off.Text)
	}
	if off.Total != 0 || len(off.Lines) != 0 {
		t.Fatalf("with redaction off nothing may be reported as rewritten: %+v", off)
	}
	// Every category is in clear, whether the caller asked for pseudonyms or not.
	if len(off.InClear) != len(policies) {
		t.Fatalf("all %d categories must be reported in clear, got %d", len(policies), len(off.InClear))
	}

	on := PreviewSample(sample, policies, true)
	if strings.Contains(on.Text, "someone@example.test") {
		t.Fatalf("with redaction on the value must be rewritten: %q", on.Text)
	}
	if on.Total == 0 {
		t.Fatalf("with redaction on the rewrite must be counted")
	}
	if len(on.InClear) != 0 {
		t.Fatalf("a pseudonym policy leaves nothing in clear, got %v", on.InClear)
	}
}

// A category switched off is skipped by the detector, so its Matched count is
// "not measured" rather than "none found". The flag is the only thing that
// tells the two apart, and a reader must not read 0 as "clean".
func TestPreviewSampleSeparatesOffCategoriesFromCleanOnes(t *testing.T) {
	policies := DefaultPolicies()
	for kind := range policies {
		policies[kind] = PolicyMask
	}
	sample := "mail me at someone@example.test"
	preview := PreviewSample(sample, policies, true)
	for _, category := range preview.Categories {
		switch category.Kind {
		case KindEmail:
			if category.LeavesInClear || category.Matched == 0 {
				t.Fatalf("a matched category must be measured: %+v", category)
			}
		default:
			// Nothing else occurs in the sample. That is "measured, none found",
			// so it must not be flagged as left in clear.
			if category.LeavesInClear {
				t.Fatalf("a policy that is on must not be reported as in clear: %+v", category)
			}
			if category.Matched != 0 {
				t.Fatalf("no other kind occurs in the sample: %+v", category)
			}
		}
	}

	offOne := DefaultPolicies()
	offOne[KindEmail] = PolicyOff
	preview = PreviewSample(sample, offOne, true)
	for _, category := range preview.Categories {
		if category.Kind != KindEmail {
			continue
		}
		if !category.LeavesInClear || category.Matched != 0 {
			t.Fatalf("an off category must be flagged and unmeasured: %+v", category)
		}
	}
	if !strings.Contains(preview.Text, "someone@example.test") {
		t.Fatalf("an off category must go out verbatim: %q", preview.Text)
	}
}

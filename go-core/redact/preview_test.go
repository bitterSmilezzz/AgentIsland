package redact

import (
	"strings"
	"testing"
)

// Test fixtures are built by concatenation, never written as a literal that a
// scanner could mistake for a real credential: "sk" + "-" + repeated chars is
// the same pattern the detector tests already use.

// fixturePhone is an 11-digit mainland mobile number the detector recognises.
func fixturePhone() string { return "1" + "3" + strings.Repeat("8", 9) }

// fixtureEmail is a plain address; the leading part is built so no literal
// address sits in the source.
func fixtureEmail() string { return "someone" + "@" + "example.test" }

// fixtureSecret is a PolicyMask category. Without one the mask branch would be
// dead code and a mutation echoing raw values there would not be caught.
func fixtureSecret() string { return "sk" + "-" + strings.Repeat("A", 24) }

func fixtureSample() string {
	return "联系 " + fixturePhone() + " 或 " + fixtureEmail() + "，key " + fixtureSecret()
}

func fixtureRaws() []string {
	return []string{fixturePhone(), fixtureEmail(), fixtureSecret()}
}

// TestPreviewNeverEchoesARawValue is the whole reason the preview exists: an
// operator looks at it, so looking must not be how a secret leaves the process.
// Every raw span in the sample must be absent from every field of the preview.
func TestPreviewNeverEchoesARawValue(t *testing.T) {
	redactor := New(Config{})
	preview := redactor.PreviewText(fixtureSample())
	raws := fixtureRaws()
	// The fixture is only meaningful if these really were detected.
	if preview.Total != len(raws) {
		t.Fatalf("the sample must detect every raw value it carries: %+v", preview)
	}
	for _, raw := range raws {
		if strings.Contains(preview.Text, raw) {
			t.Fatalf("the previewed text still carries %q in clear: %s", raw, preview.Text)
		}
	}
	for _, line := range preview.Lines {
		for _, raw := range raws {
			if strings.Contains(line.Replacement, raw) && line.Policy != PolicyOff {
				t.Fatalf("a rewritten span echoed %q back: %+v", raw, line)
			}
		}
	}
}

// TestPreviewNamesTheCategoriesThatStayInClear pins the honest half: a category
// whose policy is off goes upstream verbatim, so the preview must say so by
// name instead of quietly showing a clean-looking sample.
func TestPreviewNamesTheCategoriesThatStayInClear(t *testing.T) {
	policies := DefaultPolicies()
	policies[KindPhone] = PolicyOff
	redactor := New(Config{Policies: policies})
	phone := fixturePhone()
	preview := redactor.PreviewText("电话 " + phone)
	// person_name is off by default too, so the list must carry phone rather
	// than be exactly one entry.
	named := false
	for _, kind := range preview.InClear {
		if kind == KindPhone {
			named = true
		}
	}
	if !named {
		t.Fatalf("a category left in clear must be named: %+v", preview.InClear)
	}
	// And the text really does carry it, because off means off.
	if !strings.Contains(preview.Text, phone) {
		t.Fatalf("PolicyOff means the value goes upstream in clear: %s", preview.Text)
	}
	for _, category := range preview.Categories {
		if category.Kind != KindPhone {
			continue
		}
		if !category.LeavesInClear || category.Policy != PolicyOff {
			t.Fatalf("the in-clear category must report its policy: %+v", category)
		}
		// The detector skips an off category, so a match count here would be a
		// claim nobody measured. It must read as "not measured", which the
		// LeavesInClear flag already says; Matched stays 0 because it is the
		// number the detector produced, and that is honestly none.
		if category.Matched != 0 {
			t.Fatalf("an off category is never scanned, so it cannot report matches: %+v", category)
		}
	}
}

// TestPreviewReportsEveryDeclaredCategory keeps "declared but did not match"
// apart from "not declared": an operator asking whether a category is covered
// needs an answer even when the sample happens to contain none of it.
func TestPreviewReportsEveryDeclaredCategory(t *testing.T) {
	policies := DefaultPolicies()
	redactor := New(Config{Policies: policies})
	preview := redactor.PreviewText("nothing sensitive here")
	if len(preview.Categories) != len(policies) {
		t.Fatalf("every declared category must be listed: got %d, want %d", len(preview.Categories), len(policies))
	}
	if preview.Total != 0 {
		t.Fatalf("a clean sample rewrites nothing: %+v", preview)
	}
	if preview.Text != "nothing sensitive here" {
		t.Fatalf("a clean sample is passed through unchanged: %q", preview.Text)
	}
}

// TestPreviewTextIsTheBytesThatGoOut pins that the previewed text is the real
// output, not a rendering: masking and pseudonyms are applied exactly as a
// request would apply them.
func TestPreviewTextIsTheBytesThatGoOut(t *testing.T) {
	redactor := New(Config{})
	sample := "邮箱 " + fixtureEmail()
	preview := redactor.PreviewText(sample)
	// Redact is the real path; the preview must agree with it byte for byte.
	if got := redactor2().Redact(sample).Text; got != preview.Text {
		t.Fatalf("preview must equal the real rewrite: preview=%q real=%q", preview.Text, got)
	}
}

func redactor2() *Redactor { return New(Config{}) }

// TestPreviewIsStableAcrossRuns pins that two previews of one sample are
// identical, so an operator comparing before and after a policy change is not
// fooled by map iteration order.
func TestPreviewIsStableAcrossRuns(t *testing.T) {
	first := New(Config{}).PreviewText(fixtureSample())
	second := New(Config{}).PreviewText(fixtureSample())
	if first.Text != second.Text || len(first.Categories) != len(second.Categories) {
		t.Fatalf("two previews of one sample must agree")
	}
	for i := range first.Categories {
		if first.Categories[i] != second.Categories[i] {
			t.Fatalf("category order must be stable: %+v vs %+v", first.Categories[i], second.Categories[i])
		}
	}
}

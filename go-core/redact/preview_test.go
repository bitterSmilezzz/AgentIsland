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

// TestPreviewLinesPointAtTheirReplacement pins the one thing offsets are good
// for: telling two rewritten occurrences of the same value apart. Without them
// the reader gets two identical lines and cannot say which one is where.
func TestPreviewLinesPointAtTheirReplacement(t *testing.T) {
	email := fixtureEmail()
	// The emoji is load-bearing: it is one rune and four bytes, so a preview
	// that reported byte offsets would slice mid-character below and fail.
	sample := "😀 第一个 " + email + "，第二个又写了一遍 " + email + "。"
	preview := New(Config{}).PreviewText(sample)
	if !strings.Contains(preview.Text, "😀") {
		t.Fatalf("the sample must keep its multi-byte rune for this test to mean anything: %q", preview.Text)
	}
	if preview.Total != 2 || len(preview.Lines) != 2 {
		t.Fatalf("the sample writes the address twice: %+v", preview)
	}
	runes := []rune(preview.Text)
	previousEnd := 0
	for i, line := range preview.Lines {
		if line.Start < previousEnd {
			t.Fatalf("line %d must come after the one before it: %+v", i, line)
		}
		if line.End <= line.Start || line.End > len(runes) {
			t.Fatalf("line %d has no usable span in the rewritten text: %+v len=%d", i, line, len(runes))
		}
		if got := string(runes[line.Start:line.End]); got != line.Replacement {
			t.Fatalf("line %d must point at its own replacement: span=[%d,%d) holds %q, replacement is %q", i, line.Start, line.End, got, line.Replacement)
		}
		previousEnd = line.End
	}
	// Same value, same placeholder, two places: the offsets are what survives.
	if preview.Lines[0].Replacement != preview.Lines[1].Replacement {
		t.Fatalf("one value rewritten twice keeps one placeholder: %+v", preview.Lines)
	}
	if preview.Lines[0].Start == preview.Lines[1].Start {
		t.Fatalf("two occurrences must not collapse onto one position: %+v", preview.Lines)
	}
}

// TestPreviewPositionsAreRunesNotBytes names the unit outright, because the
// caller that gets this wrong renders a plausible-looking but shifted sample.
func TestPreviewPositionsAreRunesNotBytes(t *testing.T) {
	email := fixtureEmail()
	preview := New(Config{}).PreviewText("中文前缀 " + email)
	if preview.Total != 1 || len(preview.Lines) != 1 {
		t.Fatalf("one address, one line: %+v", preview)
	}
	line := preview.Lines[0]
	// Where the replacement starts, measured both ways.
	byteIndex := strings.Index(preview.Text, line.Replacement)
	runeIndex := len([]rune(preview.Text[:byteIndex]))
	if runeIndex == byteIndex {
		t.Fatalf("the sample must separate byte and rune offsets to test the unit: %q", preview.Text)
	}
	if line.Start != runeIndex {
		t.Fatalf("offsets are counted in runes: got start=%d want %d (byte index is %d)", line.Start, runeIndex, byteIndex)
	}
}

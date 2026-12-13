package workspaces

import (
	"strings"
	"testing"
)

// validateDraft and validate() are two gates over the same rules: Save calls the
// first, and every write/read calls the second. That redundancy is deliberate, but
// it also means neither had a test of its own -- deleting either kept the package
// green because the other still refused the same inputs. Pin the rules on the
// function itself, so a change to one gate is visible even when the other agrees.
func TestValidateDraftRefusesEachRuleOnItsOwn(t *testing.T) {
	project := "6ba7b810-d9ad-11d1-80b4-00c04fd430c8"
	cases := map[string]Draft{
		"control char":     {Name: "名字", ProjectID: &project, Tools: []string{}},
		"credential shape": {Name: "sk-" + strings.Repeat("a", 24), ProjectID: &project, Tools: []string{}},
		"pem marker":       {Name: "-----BEGIN KEY-----", ProjectID: &project, Tools: []string{}},
		"too long":         {Name: strings.Repeat("名", 81), ProjectID: &project, Tools: []string{}},
		"unknown tool":     {Name: "工作", Tools: []string{"nope"}},
		"duplicate tool":   {Name: "工作", Tools: []string{"dim", "dim"}},
		"bad project id":   {Name: "工作", ProjectID: strPtr("not-a-uuid"), Tools: []string{}},
		"empty profile id": {Name: "工作", ProfileID: strPtr(""), Tools: []string{}},
		"nothing chosen":   {Name: "工作", Tools: []string{}},
	}
	// A whitespace-only name is NOT refused here: Save trims first, so by the time
	// validateDraft runs the name is already empty. Pinning it here would assert a
	// contract this function does not have; the end-to-end case in
	// TestNameAndToolRules is what covers the trimmed path (removing the TrimSpace
	// makes that case report "blank was accepted").
	for label, draft := range cases {
		if err := validateDraft(draft); err == nil {
			t.Fatalf("%s must be refused by validateDraft itself", label)
		}
	}
	// The accepting side, so a validateDraft that refuses everything also fails.
	good := Draft{Name: "工作", ProjectID: &project, Tools: []string{}}
	if err := validateDraft(good); err != nil {
		t.Fatalf("a valid draft must be accepted: %v", err)
	}
	// Exactly 80 runes is inside the bound; 81 above is not.
	edge := Draft{Name: strings.Repeat("名", 80), ProjectID: &project, Tools: []string{}}
	if err := validateDraft(edge); err != nil {
		t.Fatalf("80 runes must be accepted: %v", err)
	}
}

func strPtr(value string) *string { return &value }

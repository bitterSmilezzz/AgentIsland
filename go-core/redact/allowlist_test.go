package redact

import "testing"

// TestPolicyOffKeepsTheValueInClear pins the meaning of "off": the category is
// not protected, so its original value goes out. "Off" is not a block.
func TestPolicyOffKeepsTheValueInClear(t *testing.T) {
	policies := DefaultPolicies()
	policies[KindPhone] = PolicyOff
	r := New(Config{Policies: policies})
	phone := "139" + "0013" + "9000"
	res := r.Redact("联系 " + phone)
	if res.Text != "联系 "+phone {
		t.Fatalf("an off category must travel in clear: %q", res.Text)
	}
	if len(res.Spans) != 0 || len(r.Mapping()) != 0 {
		t.Fatalf("an off category must write no placeholder: %+v %+v", res.Spans, r.Mapping())
	}
}

// Custom tokens can have different prefixes or overlap. Restored values are
// copied as text, even if a value itself looks like a token.
func TestCustomFormatRoundTrips(t *testing.T) {
	r := New(Config{Format: func(kind Kind, _ int) string {
		if kind == KindPhone {
			return "<phone>"
		}
		return "#mail"
	}})
	phone := "139" + "0013" + "9000"
	mail := "note" + "@" + "example.test"
	input := "call " + phone + " or write to " + mail
	if got := r.Redact(input).Text; got != "call <phone> or write to #mail" {
		t.Fatalf("custom format was not used: %q", got)
	}
	for token, want := range map[string]string{"<phone>": phone, "#mail": mail} {
		if got := r.Restore(token); got != want {
			t.Fatalf("custom token %q did not round trip", token)
		}
	}
	r.LoadMapping(map[string]string{"#mailbox": "<phone>"})
	if got := r.Restore("#mailbox #unknown"); got != "<phone> #unknown" {
		t.Fatalf("longest-token or single-pass restoration failed: %q", got)
	}
}

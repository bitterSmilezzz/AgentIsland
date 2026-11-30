package server

import (
	"net/http"
	"testing"

	"agentisland.local/core/gateway"
)

// TestGovernanceTagAndRewriteAreDistinguishable pins the reason both rewrite
// outcomes carry a prefix.
//
// A tag stage and a rewrite stage both end up in the same tag list, and a reader
// of the record has to tell three things apart: a rule that labelled this
// request, a rule that edited its body, and a rule that was declared and did
// not run. Bare names would collapse the first two into one shape.
func TestGovernanceTagAndRewriteAreDistinguishable(t *testing.T) {
	up, _ := upstreamRecorder(t)
	stages := []gateway.StageConfig{
		{Name: "label", Point: gateway.StageRequest, Kind: gateway.KindTag, Pattern: "m"},
		{Name: "edit", Point: gateway.StageRequest, Kind: gateway.KindRewrite,
			Path: "model", Value: "\"m\"", OnError: gateway.OnErrorSkip},
	}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("the request must pass: %d %q", w.Code, w.Body.String())
	}
	entries := reconcile(t, s)
	if len(entries) != 1 {
		t.Fatalf("exactly one record: %+v", entries)
	}
	// A label is recorded as the value it attached plus the rule that attached
	// it. A rewrite is recorded as one prefixed outcome. Neither shape may be a
	// bare stage name, because a bare name is exactly what a label value looks
	// like and the two would become indistinguishable.
	// Both halves are required. Accepting either would let a record that lost
	// the rule name still pass, which is the failure this test exists to catch.
	var labelValue, labelRule, edited bool
	for _, tag := range entries[0].Tags {
		if tag == "m" {
			labelValue = true
		}
		if tag == governanceTaggedByPrefix+"label" {
			labelRule = true
		}
		if tag == governanceAppliedPrefix+"edit" {
			edited = true
		}
		if tag == "edit" || tag == "label" {
			t.Fatalf("a stage name alone is ambiguous in the ledger: %+v", entries[0].Tags)
		}
	}
	if !labelValue {
		t.Fatalf("the label value must reach the ledger: %+v", entries[0].Tags)
	}
	if !labelRule {
		t.Fatalf("the rule that attached the label must be named: %+v", entries[0].Tags)
	}
	if !edited {
		t.Fatalf("the rewrite must say it edited the body: %+v", entries[0].Tags)
	}
}

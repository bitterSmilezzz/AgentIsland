package server

import (
	"net/http"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// TestGovernanceRequestCeilingRefusesInsteadOfCutting pins the request-side
// ceiling: a declared limit that a body exceeds must refuse, not emit a shorter
// body. A JSON request cut at a byte offset is no longer JSON, so "truncate"
// there can only mean "this body is too large".
func TestGovernanceRequestCeilingRefusesInsteadOfCutting(t *testing.T) {
	up, seen := upstreamRecorder(t)
	stages := []gateway.StageConfig{{Name: "req-limit", Point: gateway.StageRequest, Kind: gateway.KindTruncate, Limit: 8}}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body must be 413: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "req-limit") {
		t.Fatalf("the refusal must name the stage: %q", w.Body.String())
	}
	if len(*seen) != 0 {
		t.Fatalf("nothing may reach the upstream: %d", len(*seen))
	}
	if entries := reconcile(t, s); len(entries) != 0 {
		t.Fatalf("a refused request writes no ledger entry: %+v", entries)
	}
	// The identical declaration with a ceiling the body fits must pass, which
	// is what makes the assertion above evidence rather than a coincidence.
	roomy := []gateway.StageConfig{{Name: "req-limit", Point: gateway.StageRequest, Kind: gateway.KindTruncate, Limit: 1 << 20}}
	s2 := newTestServer(t, governConfig(up.URL, true, roomy))
	if w := ask(t, s2, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("a body under the ceiling must pass: %d %q", w.Code, w.Body.String())
	}
}

// TestGovernanceTagReachesTheLedger pins that a tag is not a decoration: the
// stage matches, and the label is readable in the record of the request it
// labelled. The earlier implementation computed tags and dropped them, so the
// configuration was accepted and left no trace.
func TestGovernanceTagReachesTheLedger(t *testing.T) {
	up, seen := upstreamRecorder(t)
	stages := []gateway.StageConfig{{Name: "tag-m", Point: gateway.StageRequest, Kind: gateway.KindTag, Pattern: "m"}}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("tagging must not refuse the request: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("the request must reach the upstream: %d", len(*seen))
	}
	entries := reconcile(t, s)
	if len(entries) != 1 {
		t.Fatalf("exactly one record: %+v", entries)
	}
	// The label value is what proves the stage matched; the rule that attached it
	// is recorded beside it so the record can name what to edit. An exact count
	// would break on every record-shape change without testing the claim.
	matched := false
	for _, tag := range entries[0].Tags {
		if tag == "m" {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("the tag did not reach the ledger: %+v", entries[0])
	}
	// A non-matching pattern leaves no tag, so the field is evidence of a match
	// rather than of a declared stage.
	miss := []gateway.StageConfig{{Name: "tag-other", Point: gateway.StageRequest, Kind: gateway.KindTag, Pattern: "nomatch"}}
	s2 := newTestServer(t, governConfig(up.URL, true, miss))
	if w := ask(t, s2, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("a non-matching tag passes: %d %q", w.Code, w.Body.String())
	}
	if got := reconcile(t, s2); len(got) != 1 || len(got[0].Tags) != 0 {
		t.Fatalf("a non-matching tag must leave no label: %+v", got)
	}
}

// TestGovernanceResponseCeilingRefusesTheReply pins the response-side ceiling.
// The same reasoning as the request side applies: an answer that does not fit
// is refused, not cut into bytes the client cannot parse.
func TestGovernanceResponseCeilingRefusesTheReply(t *testing.T) {
	up, _ := upstreamRecorder(t)
	stages := []gateway.StageConfig{{Name: "resp-limit", Point: gateway.StageResponse, Kind: gateway.KindTruncate, Limit: 4}}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("an oversized reply must be refused: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "resp-limit") {
		t.Fatalf("the refusal must name the stage: %q", w.Body.String())
	}
	entries := reconcile(t, s)
	if len(entries) != 1 || entries[0].Status != "failed" || entries[0].ErrorClass != "governance_response_limit" {
		t.Fatalf("the refusal must be recorded with its class: %+v", entries)
	}
	// A ceiling the reply fits must not refuse it.
	roomy := []gateway.StageConfig{{Name: "resp-limit", Point: gateway.StageResponse, Kind: gateway.KindTruncate, Limit: 1 << 20}}
	s2 := newTestServer(t, governConfig(up.URL, true, roomy))
	if w := ask(t, s2, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("a reply under the ceiling must pass: %d %q", w.Code, w.Body.String())
	}
}

// TestGovernanceAppliesToTheEndpointSurface pins that the two ingresses share
// one decision: an endpoint request is refused by the same stage list that
// refuses a conversation request.
func TestGovernanceAppliesToTheEndpointSurface(t *testing.T) {
	up, seen := upstreamRecorder(t)
	stages := []gateway.StageConfig{{Name: "tag-m", Point: gateway.StageRequest, Kind: gateway.KindTag, Pattern: "m"}}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	w := endpointServe(t, s, endpointReq("/v1/embeddings", `{"model":"m","input":"hi"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	entries := reconcile(t, s)
	// The stage is recorded twice on purpose: once as the label it attached and
	// once as the rule that attached it. The claim being tested here is that the
	// endpoint surface runs the same stage as the conversation surface, so the
	// label value is what has to be present — an exact tag count would break on
	// every future record-shape change without testing anything more.
	if len(entries) != 1 {
		t.Fatalf("exactly one record: %+v", entries)
	}
	tagged, labelledBy := false, false
	for _, tag := range entries[0].Tags {
		if tag == "m" {
			tagged = true
		}
		if tag == governanceTaggedByPrefix+"tag-m" {
			labelledBy = true
		}
	}
	if !tagged || !labelledBy {
		t.Fatalf("the endpoint surface must apply the same stages: %+v", entries[0].Tags)
	}
	if len(*seen) != 1 {
		t.Fatalf("the request must reach the upstream: %d", len(*seen))
	}
}

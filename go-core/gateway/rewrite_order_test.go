package gateway

import (
	"strings"
	"testing"
)

// Stages run in declaration order, and a later stage sees the body an earlier
// one produced. Nothing asserted that: running them in a different order, or
// re-running one, would have left the whole package green.
func TestRewritesRunInDeclarationOrder(t *testing.T) {
	stages := []StageConfig{
		{Name: "first", Point: StageRequest, Kind: KindRewrite, Path: "model", Value: "\"one\""},
		{Name: "second", Point: StageRequest, Kind: KindRewrite, Path: "model", Value: "\"two\""},
	}
	result, err := ApplyRewrites(stages, "m", []byte("{\"model\":\"m\"}"))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(string(result.Body), "\"model\":\"two\"") {
		t.Fatalf("the later stage must overwrite the earlier one: %s", result.Body)
	}
	if len(result.Applied) != 2 || result.Applied[0] != "first" || result.Applied[1] != "second" {
		t.Fatalf("applied list must be in declaration order: %+v", result.Applied)
	}
}

// Reversing the declaration must reverse the outcome: the same fact from the
// other side, which is what catches a hard-coded order.
func TestRewriteOrderFollowsTheDeclarationNotTheName(t *testing.T) {
	stages := []StageConfig{
		{Name: "second", Point: StageRequest, Kind: KindRewrite, Path: "model", Value: "\"two\""},
		{Name: "first", Point: StageRequest, Kind: KindRewrite, Path: "model", Value: "\"one\""},
	}
	result, err := ApplyRewrites(stages, "m", []byte("{\"model\":\"m\"}"))
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !strings.Contains(string(result.Body), "\"model\":\"one\"") {
		t.Fatalf("the declared last stage must win regardless of its name: %s", result.Body)
	}
}

// A stage that cannot apply refuses before later stages run: a later stage must
// not shape a body the request will be refused for. A missing intermediate
// object is created rather than refused (that is how a rewrite injects
// stream_options), so the refusal has to come from a path that exists but is
// not an object.
func TestRefusalStopsLaterStages(t *testing.T) {
	stages := []StageConfig{
		{Name: "cannot", Point: StageRequest, Kind: KindRewrite, Path: "model.deep", Value: "1"},
		{Name: "later", Point: StageRequest, Kind: KindRewrite, Path: "temperature", Value: "0.5"},
	}
	if _, err := ApplyRewrites(stages, "m", []byte("{\"model\":\"m\"}")); err == nil {
		t.Fatal("a path that exists but is not an object must refuse")
	}
}

// A skipped stage does not stop the run: later stages still apply, and the
// skipped one stays named so the ledger can tell it apart from one that ran.
func TestSkipDoesNotStopLaterStages(t *testing.T) {
	stages := []StageConfig{
		{Name: "annotate", Point: StageRequest, Kind: KindRewrite, Path: "model.deep", Value: "1", OnError: OnErrorSkip},
		{Name: "later", Point: StageRequest, Kind: KindRewrite, Path: "temperature", Value: "0.5"},
	}
	result, err := ApplyRewrites(stages, "m", []byte("{\"model\":\"m\"}"))
	if err != nil {
		t.Fatalf("a skipped stage must not refuse: %v", err)
	}
	if !strings.Contains(string(result.Body), "\"temperature\":0.5") {
		t.Fatalf("a later stage must still apply after a skip: %s", result.Body)
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != "annotate" {
		t.Fatalf("the skip must be named: %+v", result.Skipped)
	}
	if len(result.Applied) != 1 || result.Applied[0] != "later" {
		t.Fatalf("the applying stage must be named: %+v", result.Applied)
	}
}

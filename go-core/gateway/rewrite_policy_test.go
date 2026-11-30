package gateway

import (
	"errors"
	"testing"
)

// TestRewriteOnErrorDefaultsToRefuse pins the safe default: a stage that could
// not shape this body refuses the request instead of letting it pass as if the
// stage had run. Silence is the failure mode here, not the 500.
func TestRewriteOnErrorDefaultsToRefuse(t *testing.T) {
	stages := []StageConfig{{
		Name: "needs-object", Point: StageRequest, Kind: KindRewrite,
		Path: "model", Value: "\"m\"",
	}}
	// A JSON array has no fields, so the rewrite cannot apply.
	if _, err := ApplyRewrites(stages, "m", []byte("[1,2]")); err == nil {
		t.Fatal("a stage without on_error must refuse a body it cannot shape")
	}
}

// TestRewriteOnErrorSkipForwardsAndRecords pins the opt-in: an annotating stage
// that cannot apply leaves the body alone and the request going, while the skip
// is named. Skipping silently would be the worst of both — the configuration
// looks active and does nothing.
func TestRewriteOnErrorSkipForwardsAndRecords(t *testing.T) {
	stages := []StageConfig{{
		Name: "annotate", Point: StageRequest, Kind: KindRewrite,
		Path: "stream_options.include_usage", Value: "true", OnError: OnErrorSkip,
	}}
	result, err := ApplyRewrites(stages, "m", []byte("[1,2]"))
	if err != nil {
		t.Fatalf("a skip stage must not refuse: %v", err)
	}
	if string(result.Body) != "[1,2]" {
		t.Fatalf("a skipped stage must leave the body byte for byte: %s", result.Body)
	}
	if len(result.Applied) != 0 {
		t.Fatalf("a skipped stage did not apply: %+v", result.Applied)
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != "annotate" {
		t.Fatalf("the skip must be named: %+v", result.Skipped)
	}
}

// TestRewriteOnErrorSkipStillAppliesWhenItCan pins that skip is about failures,
// not about refusing to work: when the body can carry the field, the stage runs
// and is reported as applied, never as skipped.
func TestRewriteOnErrorSkipStillAppliesWhenItCan(t *testing.T) {
	stages := []StageConfig{{
		Name: "annotate", Point: StageRequest, Kind: KindRewrite,
		Path: "include_usage", Value: "true", OnError: OnErrorSkip,
	}}
	result, err := ApplyRewrites(stages, "m", []byte(`{"model":"m"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Applied) != 1 || result.Skipped != nil {
		t.Fatalf("a stage that can run must run: applied=%v skipped=%v", result.Applied, result.Skipped)
	}
}

// TestRewriteOnErrorValueIsCheckedAtLoad pins that a misspelled policy is a load
// error. Accepting it would leave the operator believing they had chosen a
// behaviour that never existed.
func TestRewriteOnErrorValueIsCheckedAtLoad(t *testing.T) {
	plane := Governance{Enabled: true, Stages: []StageConfig{{
		Name: "r", Point: StageRequest, Kind: KindRewrite,
		Path: "model", Value: "\"m\"", OnError: "skip-silently",
	}}}
	_, err := plane.ActiveStages()
	if err == nil {
		t.Fatal("an unknown on_error value must be refused")
	}
	var refusal *GovernanceRefusal
	if !errors.As(err, &refusal) || refusal.Code != GovernanceBadRewriteOnError {
		t.Fatalf("wrong refusal: %v", err)
	}
}

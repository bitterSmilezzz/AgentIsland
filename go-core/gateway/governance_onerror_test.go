package gateway

import "testing"

// ActiveStages is the only place a governance block is validated, and the OnError
// verdict is part of that validation. Widening the accepted set kept ./gateway/
// green apart from two documentation-consistency cases that only failed because the
// docs did not mention the new word -- which is not an assertion about validity at
// all. Pin the three accepted verdicts and the refusal of anything else here, so the
// set cannot grow without someone editing this list on purpose.
func TestActiveStagesAcceptsOnlyTheThreeOnErrorVerdicts(t *testing.T) {
	stage := func(onError string) StageConfig {
		return StageConfig{Name: "annotate", Point: StageRequest, Kind: KindRewrite,
			Pattern: "messages", Path: "system", Value: "true", OnError: onError}
	}
	for _, verdict := range []string{"", OnErrorRefuse, OnErrorSkip} {
		governance := Governance{Enabled: true, Stages: []StageConfig{stage(verdict)}}
		if _, err := governance.ActiveStages(); err != nil {
			t.Fatalf("OnError %q must be accepted: %v", verdict, err)
		}
	}
	// Anything else is a config typo that would otherwise read as "the stage ran".
	for _, verdict := range []string{"ignore", "SKIP", "skip ", "refuse!", "0"} {
		governance := Governance{Enabled: true, Stages: []StageConfig{stage(verdict)}}
		_, err := governance.ActiveStages()
		if err == nil {
			t.Fatalf("OnError %q must be refused", verdict)
		}
		refusal, ok := err.(*GovernanceRefusal)
		if !ok || refusal.Code != GovernanceBadRewriteOnError {
			t.Fatalf("OnError %q: got %#v, want code %s", verdict, err, GovernanceBadRewriteOnError)
		}
	}
	// A response-point rewrite can never run, so it is refused rather than skipped.
	bad := Governance{Enabled: true, Stages: []StageConfig{{
		Name: "late", Point: StageResponse, Kind: KindRewrite,
		Pattern: "messages", Path: "system", Value: "true"}}}
	if _, err := bad.ActiveStages(); err == nil {
		t.Fatal("a response-point rewrite must be refused")
	}
}

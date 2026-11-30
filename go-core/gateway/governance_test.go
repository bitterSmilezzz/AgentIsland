package gateway

import "testing"

// TestDisabledPlaneRunsNothing is the switch the acceptance is about: with the
// plane off, a fully declared stage list must still run nothing.
func TestDisabledPlaneRunsNothing(t *testing.T) {
	plane := Governance{
		Enabled: false,
		Stages: []StageConfig{
			{Name: "deny-bad", Point: StageRequest, Kind: KindDeny, Pattern: "model-x"},
			{Name: "tag-a", Point: StageRequest, Kind: KindTag, Pattern: "model"},
		},
	}
	stages, err := plane.ActiveStages()
	if err != nil {
		t.Fatalf("a disabled plane must not fail validation: %v", err)
	}
	if len(stages) != 0 {
		t.Fatalf("a disabled plane must expose no stages: %+v", stages)
	}
	if verdicts := ApplyStages(stages, StageRequest, "model-x", 0); len(verdicts) != 0 {
		t.Fatalf("a disabled plane must decide nothing: %+v", verdicts)
	}
	// The same declaration switched on does deny, which is what makes the
	// assertion above evidence rather than a coincidence.
	plane.Enabled = true
	stages, err = plane.ActiveStages()
	if err != nil {
		t.Fatal(err)
	}
	verdicts := ApplyStages(stages, StageRequest, "model-x", 0)
	if len(verdicts) != 1 || !verdicts[0].Denied {
		t.Fatalf("an enabled plane must deny: %+v", verdicts)
	}
}

// TestDenyStopsTheRun pins "refused means refused": later stages must not add
// tags to a request that was already denied.
func TestDenyStopsTheRun(t *testing.T) {
	stages := []StageConfig{
		{Name: "deny-x", Point: StageRequest, Kind: KindDeny, Pattern: "x"},
		{Name: "tag-x", Point: StageRequest, Kind: KindTag, Pattern: "x"},
	}
	verdicts := ApplyStages(stages, StageRequest, "model-x", 0)
	if len(verdicts) != 1 || !verdicts[0].Denied || verdicts[0].Name != "deny-x" {
		t.Fatalf("the run must stop at the denial: %+v", verdicts)
	}
	// A non-matching deny does not stop the run.
	passThrough := ApplyStages(stages, StageRequest, "other", 0)
	if len(passThrough) != 0 {
		t.Fatalf("a non-matching deny must decide nothing: %+v", passThrough)
	}
}

// TestStagesOnlyRunAtTheirPoint keeps a request stage from acting on a reply.
func TestStagesOnlyRunAtTheirPoint(t *testing.T) {
	stages := []StageConfig{
		{Name: "req-tag", Point: StageRequest, Kind: KindTag, Pattern: "m"},
		{Name: "resp-truncate", Point: StageResponse, Kind: KindTruncate, Limit: 10},
	}
	if got := ApplyStages(stages, StageRequest, "m", 100); len(got) != 1 || got[0].Name != "req-tag" {
		t.Fatalf("request point: %+v", got)
	}
	if got := ApplyStages(stages, StageResponse, "m", 100); len(got) != 1 || got[0].TruncatedTo != 10 {
		t.Fatalf("response point: %+v", got)
	}
	// A body under the limit is not truncated.
	if got := ApplyStages(stages, StageResponse, "m", 5); len(got) != 0 {
		t.Fatalf("a small body must pass: %+v", got)
	}
	// A ceiling declared at the request point refuses instead of cutting the
	// body: a JSON body truncated at a byte offset is not JSON any more, and
	// forwarding it would turn a policy decision into a malformed request.
	requestCeiling := []StageConfig{{Name: "req-limit", Point: StageRequest, Kind: KindTruncate, Limit: 10}}
	got := ApplyStages(requestCeiling, StageRequest, "m", 100)
	if len(got) != 1 || !got[0].Denied || got[0].TruncatedTo != 10 {
		t.Fatalf("a request-side ceiling must refuse: %+v", got)
	}
	if got := ApplyStages(requestCeiling, StageRequest, "m", 5); len(got) != 0 {
		t.Fatalf("a body under the request ceiling must pass: %+v", got)
	}
}

// TestGovernanceRefusals pins each load-time refusal: a stage that cannot run
// correctly must be refused before it can change traffic.
func TestGovernanceRefusals(t *testing.T) {
	cases := []struct {
		name   string
		stages []StageConfig
		code   string
	}{
		{"empty name", []StageConfig{{Point: StageRequest, Kind: KindTag, Pattern: "x"}}, GovernanceEmptyName},
		{"duplicate name", []StageConfig{
			{Name: "a", Point: StageRequest, Kind: KindTag, Pattern: "x"},
			{Name: "a", Point: StageRequest, Kind: KindTag, Pattern: "y"},
		}, GovernanceDuplicateName},
		{"unknown point", []StageConfig{{Name: "a", Point: "somewhere", Kind: KindTag, Pattern: "x"}}, GovernanceUnknownPoint},
		// "rewrite" used to stand here as the example of a kind that does not
		// exist. It exists now, so this fixture names one that does not: a
		// refusal case has to keep refusing for the reason it claims.
		{"unknown kind", []StageConfig{{Name: "a", Point: StageRequest, Kind: "transform", Pattern: "x"}}, GovernanceUnknownKind},
		{"missing pattern", []StageConfig{{Name: "a", Point: StageRequest, Kind: KindDeny}}, GovernanceMissingPattern},
		{"bad limit", []StageConfig{{Name: "a", Point: StageResponse, Kind: KindTruncate, Limit: 0}}, GovernanceBadLimit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plane := Governance{Enabled: true, Stages: tc.stages}
			_, err := plane.ActiveStages()
			refusal, ok := err.(*GovernanceRefusal)
			if !ok || refusal.Code != tc.code {
				t.Fatalf("want %q, got %v", tc.code, err)
			}
		})
	}
}

// TestOrderIsDeclarationOrder keeps the operator's order, since two stages can
// both match and the first one's decision is the one that counts.
func TestOrderIsDeclarationOrder(t *testing.T) {
	stages := []StageConfig{
		{Name: "first", Point: StageRequest, Kind: KindTag, Pattern: "m"},
		{Name: "second", Point: StageRequest, Kind: KindTag, Pattern: "m"},
	}
	verdicts := ApplyStages(stages, StageRequest, "m", 0)
	if len(verdicts) != 2 || verdicts[0].Name != "first" || verdicts[1].Name != "second" {
		t.Fatalf("declaration order: %+v", verdicts)
	}
}

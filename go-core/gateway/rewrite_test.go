package gateway

import (
	"encoding/json"
	"errors"
	"testing"
)

// TestRewriteFieldKeepsEveryOtherByte pins the reason a rewrite splices rather
// than unmarshals: the bytes outside the replaced value are the same bytes, in
// the same order, with the same number spelling. A round trip through a map
// would silently reorder keys and rewrite 1e6 as 1000000, so a request the
// operator only asked to annotate would arrive different.
func TestRewriteFieldKeepsEveryOtherByte(t *testing.T) {
	body := []byte("{\"model\":\"m\",\"temperature\":1e6,\"nested\":{\"keep\":\"yes\"}}")
	out, err := RewriteField(body, "temperature", json.RawMessage("0.2"))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\"model\":\"m\",\"temperature\":0.2,\"nested\":{\"keep\":\"yes\"}}"
	if string(out) != want {
		t.Fatalf("splice changed more than the value:\n got %s\nwant %s", out, want)
	}
}

// TestRewriteFieldInsertsMissingKey pins injection, which is the usual reason
// to declare a rewrite: an upstream that only reports usage when asked needs
// the asking field added to a body whose shape the caller controls.
func TestRewriteFieldInsertsMissingKey(t *testing.T) {
	// A missing intermediate object is built, not refused: an upstream that
	// only reports usage when asked needs stream_options, and a caller body
	// rarely carries an empty one.
	out, err := RewriteField([]byte("{\"model\":\"m\"}"), "stream_options.include_usage", json.RawMessage("true"))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "{\"model\":\"m\",\"stream_options\":{\"include_usage\":true}}" {
		t.Fatalf("nested insert: %s", out)
	}
	out, err = RewriteField([]byte("{\"model\":\"m\"}"), "include_usage", json.RawMessage("true"))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "{\"model\":\"m\",\"include_usage\":true}" {
		t.Fatalf("insertion: %s", out)
	}
	// An empty object takes the member without a leading comma, which is the
	// one case where a naive append produces invalid JSON.
	out, err = RewriteField([]byte("{}"), "a", json.RawMessage("1"))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "{\"a\":1}" {
		t.Fatalf("empty object: %s", out)
	}
}

// TestRewriteRefusesBodiesItCannotEdit pins the refusal instead of a silent
// pass-through: a stage that matched but could not apply must not forward the
// unmodified body, because the operator would never learn the rewrite did
// nothing.
func TestRewriteRefusesBodiesItCannotEdit(t *testing.T) {
	if _, err := RewriteField([]byte("not json"), "a", json.RawMessage("1")); !errors.Is(err, ErrRewriteNotJSONObject) {
		t.Fatalf("a non-object body must be refused: %v", err)
	}
	if _, err := RewriteField([]byte("[1,2]"), "a", json.RawMessage("1")); !errors.Is(err, ErrRewriteNotJSONObject) {
		t.Fatalf("an array body has no fields: %v", err)
	}
	if _, err := RewriteField([]byte("{\"a\":1}"), "a.b", json.RawMessage("2")); !errors.Is(err, ErrRewriteParentNotObject) {
		t.Fatalf("a scalar parent cannot take a child: %v", err)
	}
}

// TestRewriteStageIsRefusedWhenItCouldNotRun pins that a rewrite is validated
// at load. A response-point rewrite or a path with an empty step would be a
// switch wired to nothing, and configuration that cannot run must not be
// accepted.
func TestRewriteStageIsRefusedWhenItCouldNotRun(t *testing.T) {
	cases := []struct {
		name  string
		stage StageConfig
		code  string
	}{
		{"response point", StageConfig{Name: "r", Point: StageResponse, Kind: KindRewrite, Path: "a", Value: "1"}, GovernanceBadRewritePoint},
		{"empty step", StageConfig{Name: "r", Point: StageRequest, Kind: KindRewrite, Path: "a..b", Value: "1"}, GovernanceBadRewritePath},
		{"no path", StageConfig{Name: "r", Point: StageRequest, Kind: KindRewrite, Value: "1"}, GovernanceBadRewritePath},
		{"bad literal", StageConfig{Name: "r", Point: StageRequest, Kind: KindRewrite, Path: "a", Value: "not json"}, GovernanceBadRewriteValue},
		{"two values", StageConfig{Name: "r", Point: StageRequest, Kind: KindRewrite, Path: "a", Value: "1 2"}, GovernanceBadRewriteValue},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := Governance{Enabled: true, Stages: []StageConfig{c.stage}}
			_, err := g.ActiveStages()
			if err == nil {
				t.Fatalf("stage must be refused: %+v", c.stage)
			}
			var refusal *GovernanceRefusal
			if !errors.As(err, &refusal) || refusal.Code != c.code {
				t.Fatalf("wrong code: %v (want %s)", err, c.code)
			}
		})
	}
	// The same stage at the request point is accepted, which is what makes the
	// refusals above about the declaration rather than about rewrites.
	good := Governance{Enabled: true, Stages: []StageConfig{{Name: "r", Point: StageRequest, Kind: KindRewrite, Path: "a", Value: "1"}}}
	if _, err := good.ActiveStages(); err != nil {
		t.Fatalf("a valid rewrite must load: %v", err)
	}
}

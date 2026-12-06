package convert

import (
	"encoding/json"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// The alias is honoured by changing exactly one field. Everything else in the
// body must survive, so the upstream sees the same request it would have seen
// without the alias.
func TestRewriteModelChangesOnlyTheModelField(t *testing.T) {
	body := []byte(`{"model":"alias-name","messages":[{"role":"user","content":"hi"}],"temperature":0.2}`)
	out, err := RewriteModel(gateway.ProtocolChat, body, "upstream-name")
	if err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("output is not JSON: %v", err)
	}
	var model string
	if err := json.Unmarshal(got["model"], &model); err != nil {
		t.Fatal(err)
	}
	if model != "upstream-name" {
		t.Fatalf("model field not rewritten: %q", model)
	}
	var want any
	if err := json.Unmarshal(body, &want); err != nil {
		t.Fatal(err)
	}
	original := want.(map[string]any)
	for key, value := range original {
		if key == "model" {
			continue
		}
		var round any
		if err := json.Unmarshal(got[key], &round); err != nil {
			t.Fatalf("%s lost: %v", key, err)
		}
		if !jsonEqual(round, value) {
			t.Fatalf("%s changed:\n got %v\nwant %v", key, round, value)
		}
	}
}

// Gemini carries the model in the URL path, so its body has none to rewrite. It
// must be returned untouched rather than gaining a model field the upstream
// would reject as disagreeing with the path.
func TestRewriteModelLeavesGeminiBodiesAlone(t *testing.T) {
	body := []byte(`{"contents":[{"parts":[{"text":"hi"}]}]}`)
	out, err := RewriteModel(gateway.ProtocolGemini, body, "some-model")
	if err != nil {
		t.Fatalf("gemini body must pass through: %v", err)
	}
	if string(out) != string(body) {
		t.Fatalf("gemini body changed:\n got %s\nwant %s", out, body)
	}
	if strings.Contains(string(out), "some-model") {
		t.Fatalf("the model leaked into a gemini body: %s", out)
	}
}

// An empty target is a caller bug, not something to write into the request.
func TestRewriteModelRefusesAnEmptyTarget(t *testing.T) {
	if _, err := RewriteModel(gateway.ProtocolChat, []byte(`{"model":"a"}`), ""); err == nil {
		t.Fatal("an empty model must be refused")
	}
}

// A body that is not a JSON object has no field to rewrite. Writing "model" into
// a JSON array or a scalar would silently change the wire format.
func TestRewriteModelRefusesANonObjectBody(t *testing.T) {
	cases := []string{`[]`, `null`, `"text"`, `42`, `not json`, ""}
	for _, body := range cases {
		if _, err := RewriteModel(gateway.ProtocolChat, []byte(body), "m"); err == nil {
			t.Errorf("must be refused: %q", body)
		}
	}
	// An object without a model field still gains one: that is the alias case.
	out, err := RewriteModel(gateway.ProtocolChat, []byte(`{"prompt":"hi"}`), "m")
	if err != nil {
		t.Fatalf("a plain object must be rewritable: %v", err)
	}
	if !strings.Contains(string(out), "model") {
		t.Fatalf("the model field is missing: %s", out)
	}
}

func jsonEqual(a, b any) bool {
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(left) == string(right)
}

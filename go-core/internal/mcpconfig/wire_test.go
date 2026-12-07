package mcpconfig

import (
	"encoding/json"
	"strings"
	"testing"
)

// The wire format is a contract with the Rust-era on-disk documents: an
// unknown field must be refused rather than silently dropped, because a future
// field would otherwise vanish on the next write.
func TestWireRefusesUnknownFields(t *testing.T) {
	data := []byte(`{"name":"n","enabled":true,"transport":{"kind":"http","url":"https://x","extra":1}}`)
	var draft Draft
	if err := json.Unmarshal(data, &draft); err == nil {
		t.Fatal("an unknown field inside the transport must be refused")
	}
	outer := []byte(`{"name":"n","enabled":true,"transport":{"kind":"http","url":"https://x"},"extra":1}`)
	if err := json.Unmarshal(outer, &draft); err == nil {
		t.Fatal("an unknown field at the top level must be refused")
	}
}

// Every variant field is required. A half-specified transport would otherwise
// reach the writer as a server with no command or no URL.
func TestWireRefusesHalfSpecifiedTransports(t *testing.T) {
	cases := []struct{ name, body string }{
		{"http without url", `{"kind":"http"}`},
		{"stdio without command", `{"kind":"stdio","args":[],"env_vars":[]}`},
		{"stdio without args", `{"kind":"stdio","command":"c","env_vars":[]}`},
		{"stdio without env_vars", `{"kind":"stdio","command":"c","args":[]}`},
		{"unknown kind", `{"kind":"sse","url":"https://x"}`},
		{"not json", `nope`},
	}
	for _, tc := range cases {
		var transport Transport
		if err := json.Unmarshal([]byte(tc.body), &transport); err == nil {
			t.Errorf("%s: must be refused, got %+v", tc.name, transport)
		}
	}
	// A draft missing any of the three top-level fields is refused too.
	for _, body := range []string{
		`{"name":"n","enabled":true}`,
		`{"name":"n","transport":{"kind":"http","url":"https://x"}}`,
		`{"enabled":true,"transport":{"kind":"http","url":"https://x"}}`,
	} {
		var draft Draft
		if err := json.Unmarshal([]byte(body), &draft); err == nil {
			t.Errorf("an incomplete draft must be refused: %s", body)
		}
	}
}

// Round-tripping must reproduce the Rust field order and must omit the other
// variant's fields entirely; a stale command in an http transport must not
// reach the file.
func TestWireRoundTripsEachVariant(t *testing.T) {
	httpTransport := Transport{Kind: "http", URL: "https://x", Command: "stale", Args: []string{"a"}, EnvVars: []string{"E"}}
	encoded, err := json.Marshal(httpTransport)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text := string(encoded)
	if !strings.Contains(text, `"kind":"http"`) || strings.Contains(text, "stale") || strings.Contains(text, `"args"`) {
		t.Fatalf("http variant leaked the other variant's fields: %s", text)
	}
	if i, j := strings.Index(text, `"kind"`), strings.Index(text, `"url"`); i < 0 || j < 0 || i > j {
		t.Fatalf("kind must come first: %s", text)
	}

	stdioTransport := Transport{Kind: "stdio", Command: "c", Args: []string{}, EnvVars: []string{}, URL: "stale-url"}
	encoded, err = json.Marshal(stdioTransport)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	text = string(encoded)
	if strings.Contains(text, "stale-url") {
		t.Fatalf("stdio variant leaked a url: %s", text)
	}
	var back Transport
	if err := json.Unmarshal(encoded, &back); err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if back.Kind != "stdio" || back.Command != "c" || len(back.Args) != 0 || len(back.EnvVars) != 0 {
		t.Fatalf("round trip changed the value: %+v", back)
	}
}

// A nil args/env slice must serialise as an empty array, not null: the Rust
// reader expects a list and a null would be a type error there.
func TestWireEmitsEmptyArraysNotNull(t *testing.T) {
	encoded, err := json.Marshal(Transport{Kind: "stdio", Command: "c"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(encoded), `"args":null`) || strings.Contains(string(encoded), `"env_vars":null`) {
		t.Fatalf("nil slices must serialise as empty arrays: %s", encoded)
	}
}

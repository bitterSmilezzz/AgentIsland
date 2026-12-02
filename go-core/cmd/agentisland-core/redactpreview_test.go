package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// redactPreviewConfig writes a config whose redaction plane keeps the default
// policies and leaves phone detection on. Only the pieces the preview needs are
// declared, so the fixture cannot drift into testing an unrelated plane.
func redactPreviewConfig(t *testing.T, enabled bool) string {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "config.yaml")
	body := `schema_version: 1
listen: {host: 127.0.0.1, port: 3425}
upstreams:
  - name: up
    base_url: https://api.example.com/v1
    auth_ref: ENV:K
    models: [m]
tokens:
  - id: local
    hash: sha256:abc
    allow_models: ["*"]
routes:
  - model: m
    strategy: order
    members: [up]
redaction:
  enabled: ` + map[bool]string{true: "true", false: "false"}[enabled] + `
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type redactPreviewOutput struct {
	SchemaVersion int  `json:"schema_version"`
	Enabled       bool `json:"enabled"`
	Preview       struct {
		Text       string   `json:"text"`
		Total      int      `json:"total"`
		InClear    []string `json:"in_clear"`
		Categories []struct {
			Kind          string `json:"kind"`
			Policy        string `json:"policy"`
			Matched       int    `json:"matched"`
			LeavesInClear bool   `json:"leaves_in_clear"`
		} `json:"categories"`
		Lines []struct {
			Kind        string `json:"kind"`
			Policy      string `json:"policy"`
			Replacement string `json:"replacement"`
			Count       int    `json:"count"`
			Start       int    `json:"start"`
			End         int    `json:"end"`
		} `json:"lines"`
	} `json:"preview"`
}

// TestRedactPreviewShowsWhatGoesOutWithoutEchoingIt is the end-to-end shape:
// a real config on disk, a real sample, and a document that says what would
// leave the machine while never repeating the identifier itself.
func TestRedactPreviewShowsWhatGoesOutWithoutEchoingIt(t *testing.T) {
	configPath := redactPreviewConfig(t, true)
	// Built by concatenation so no literal phone sits in the source.
	phone := "1" + "3" + strings.Repeat("8", 9)
	captured, code, err := captureStdout(func() int {
		return runGatewayRedactPreview([]string{"--config", configPath, "--text", "电话 " + phone})
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Fatalf("a preview of a readable config must succeed: code=%d out=%s", code, captured)
	}
	var out redactPreviewOutput
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("the preview must be one JSON document: %v\n%s", err, captured)
	}
	if !out.Enabled || out.SchemaVersion != 1 {
		t.Fatalf("a declared redaction plane is reported enabled: %+v", out)
	}
	if out.Preview.Total != 1 {
		t.Fatalf("the sample carries exactly one phone number: %+v", out.Preview)
	}
	// The whole point: the identifier is rewritten, and the document does not
	// carry it anywhere.
	if strings.Contains(captured, phone) {
		t.Fatalf("the preview echoed the identifier it exists to protect:\n%s", captured)
	}
	if !strings.Contains(out.Preview.Text, "[[PHONE_1]]") {
		t.Fatalf("the previewed text must be the rewritten text: %s", out.Preview.Text)
	}
	// person_name is off by default, so it must be named as leaving in clear.
	named := false
	for _, kind := range out.Preview.InClear {
		if kind == "person_name" {
			named = true
		}
	}
	if !named {
		t.Fatalf("categories the policy leaves in clear must be named: %+v", out.Preview.InClear)
	}
}

// TestRedactPreviewReportsDisabledPlaneAsDisabled keeps "checked and clean"
// apart from "nothing ran": with the plane off every category leaves in clear,
// and saying "0 rewritten" instead would read as a clean bill of health.
func TestRedactPreviewReportsDisabledPlaneAsDisabled(t *testing.T) {
	configPath := redactPreviewConfig(t, false)
	// Built by concatenation so no literal phone sits in the source.
	phone := "1" + "3" + strings.Repeat("8", 9)
	captured, code, err := captureStdout(func() int {
		return runGatewayRedactPreview([]string{"--config", configPath, "--text", "电话 " + phone})
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Fatalf("a disabled plane is still a readable config: code=%d out=%s", code, captured)
	}
	var out redactPreviewOutput
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("the preview must be one JSON document: %v\n%s", err, captured)
	}
	if out.Enabled {
		t.Fatalf("a disabled plane must not be reported as enabled: %+v", out)
	}
	// Disabled means the sample goes out in clear, and the document says so.
	// This is the one case where the identifier appears: redaction is off, so
	// hiding it would be the lie.
	if !strings.Contains(out.Preview.Text, phone) {
		t.Fatalf("a disabled plane sends the sample in clear: %s", out.Preview.Text)
	}
}

// TestRedactPreviewRefusesMisuse pins the argument contract: an explicit
// --apply style flag set that makes no sense is refused with exit 2 rather than
// silently previewing something else.
func TestRedactPreviewRefusesMisuse(t *testing.T) {
	configPath := redactPreviewConfig(t, true)
	for _, args := range [][]string{
		{"--config", configPath},                           // no sample at all
		{"--config", configPath, "--text", "x", "--stdin"}, // two sources
		{"--text", "x"},                                    // no config
		{"--config", configPath, "--text", ""},             // empty sample
		{"--config", configPath, "--text", "x", "extra"},   // stray argument
	} {
		_, code, err := captureStdout(func() int { return runGatewayRedactPreview(args) })
		if err != nil {
			t.Fatal(err)
		}
		if code != 2 {
			t.Fatalf("misuse must exit 2: args=%v code=%d", args, code)
		}
	}
}

// TestRedactPreviewCarriesHitPositions pins the CLI half of "where was it
// rewritten": the document has to name each hit's span in the rewritten text,
// in the same unit the desktop highlighter slices by (runes), or an operator
// reading the JSON is back to counting characters by hand.
func TestRedactPreviewCarriesHitPositions(t *testing.T) {
	configPath := redactPreviewConfig(t, true)
	// Built by concatenation so no literal phone sits in the source. The emoji
	// keeps byte and rune offsets apart.
	phone := "1" + "3" + strings.Repeat("8", 9)
	captured, code, err := captureStdout(func() int {
		return runGatewayRedactPreview([]string{"--config", configPath, "--text", "😀 联系方式 " + phone})
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Fatalf("a preview of a readable config must succeed: code=%d out=%s", code, captured)
	}
	var out redactPreviewOutput
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("the preview must be one JSON document: %v\n%s", err, captured)
	}
	if len(out.Preview.Lines) != 1 {
		t.Fatalf("one phone number, one line: %+v", out.Preview.Lines)
	}
	line := out.Preview.Lines[0]
	if line.Kind != "phone" || line.Start == 0 {
		t.Fatalf("the line must carry its kind and a start past the sample's prefix: %+v", line)
	}
	runes := []rune(out.Preview.Text)
	if line.End <= line.Start || line.End > len(runes) {
		t.Fatalf("the span must fit inside the rewritten text: %+v len=%d", line, len(runes))
	}
	if got := string(runes[line.Start:line.End]); got != line.Replacement {
		t.Fatalf("the span must hold the replacement: [%d,%d) holds %q, replacement is %q", line.Start, line.End, got, line.Replacement)
	}
	// The JSON keys are the lowercase ones; uppercase (Go's default) would be
	// silently invisible to every reader here.
	if !strings.Contains(captured, `"start"`) || strings.Contains(captured, `"Start"`) {
		t.Fatalf("offsets must be published under lowercase keys:\n%s", captured)
	}
}

type redactBodyOutput struct {
	SchemaVersion int    `json:"schema_version"`
	Enabled       bool   `json:"enabled"`
	BodyRewrite   bool   `json:"body_rewrite"`
	Reason        string `json:"reason"`
	Body          string `json:"body"`
	Total         int    `json:"total"`
	Hits          []struct {
		Kind        string `json:"kind"`
		Placeholder string `json:"placeholder"`
		Start       int    `json:"start"`
		End         int    `json:"end"`
	} `json:"hits"`
	Limits []string `json:"limits"`
}

// TestRedactPreviewBodyRunsTheGatewayPath pins the difference between this mode
// and the text preview: the gateway only rewrites JSON string values. A body
// whose number or key looks like a phone number must come back untouched, and
// the preview has to say so rather than look reassuringly clean.
func TestRedactPreviewBodyRunsTheGatewayPath(t *testing.T) {
	configPath := redactPreviewConfig(t, true)
	// Built by concatenation so no literal phone sits in the source. One copy is
	// a string value (rewritten) and one is a number (must not be touched).
	phone := "1" + "3" + strings.Repeat("8", 9)
	body := `{"messages":[{"role":"user","content":"call ` + phone + `"}],"max_tokens":` + phone + `}`
	captured, code, err := captureStdout(func() int {
		return runGatewayRedactPreview([]string{"--config", configPath, "--text", body, "--body"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Fatalf("a preview of a readable config must succeed: code=%d out=%s", code, captured)
	}
	var out redactBodyOutput
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("must be one JSON document: %v\n%s", err, captured)
	}
	if !out.BodyRewrite || out.SchemaVersion != 1 {
		t.Fatalf("body mode must report itself: %+v", out)
	}
	if out.Total != 1 || len(out.Hits) != 1 {
		t.Fatalf("exactly one string value carries the number: %+v", out)
	}
	// The string value was rewritten: the raw number is gone from that field.
	if strings.Contains(out.Body, `"content":"call `+phone+`"`) {
		t.Fatalf("the string value must be rewritten: %s", out.Body)
	}
	// The numeric field is untouched -- the gateway never rewrites numbers.
	if !strings.Contains(out.Body, `"max_tokens":`+phone) {
		t.Fatalf("a number that looks like a phone must stay a number: %s", out.Body)
	}
	// The preview must never echo the value in the hit list.
	if strings.Contains(captured, `"placeholder":"`+phone+`"`) {
		t.Fatalf("the hit list echoed a raw value: %s", captured)
	}
	if len(out.Limits) == 0 {
		t.Fatalf("the preview must state its own limits: %+v", out)
	}
}

// TestRedactPreviewBodyRefusesNonJSON keeps "not a request body" apart from
// "a body with nothing to rewrite": the gateway refuses a payload it cannot
// parse, so the preview must report that instead of printing a clean result.
func TestRedactPreviewBodyRefusesNonJSON(t *testing.T) {
	configPath := redactPreviewConfig(t, true)
	captured, code, err := captureStdout(func() int {
		return runGatewayRedactPreview([]string{"--config", configPath, "--text", "not json", "--body"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 {
		t.Fatalf("a readable config still succeeds: code=%d out=%s", code, captured)
	}
	var out redactBodyOutput
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("must be one JSON document: %v\n%s", err, captured)
	}
	if out.Reason == "" {
		t.Fatalf("an unparseable body must be refused with a reason: %+v", out)
	}
	if out.Body != "" || out.Total != 0 {
		t.Fatalf("a refused body must not carry a rewritten result: %+v", out)
	}
}

package wirejson

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// Encode sits on every persisted document: the task store, the schedule store,
// the mcp config and the CLI output. Its one behavioural difference from
// encoding/json is unescaping the two Unicode separators, because Go escapes
// them even with HTML escaping off and a JavaScript reader would see an escape
// instead of a character.
func TestEncodeLeavesTheUnicodeSeparatorsUnescaped(t *testing.T) {
	line := "a" + "\u2028" + "b"
	para := "c" + "\u2029" + "d"
	value := map[string]string{"line": line, "para": para, "slash": "back\\slash", "quote": "say \"hi\"", "letter": "plain"}
	out, err := Encode(value, "")
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	text := string(out)
	if strings.Contains(text, "\\u2028") || strings.Contains(text, "\\u2029") {
		t.Fatalf("the separators must not stay escaped: %s", text)
	}
	if !bytes.Contains(out, []byte(line)) || !bytes.Contains(out, []byte(para)) {
		t.Fatalf("the raw separators are missing: %s", text)
	}
	if !strings.Contains(text, `back\\slash`) {
		t.Fatalf("a literal backslash was mangled: %s", text)
	}
	if !strings.Contains(text, `say \"hi\"`) {
		t.Fatalf("a quote was mangled: %s", text)
	}
}

// Round-tripping must return the same value: unescaping is a wire convenience,
// not a semantic change.
func TestEncodeRoundTripsThroughJSON(t *testing.T) {
	text := "x" + "\u2028" + "y" + "\u2029" + "z"
	value := map[string]any{"text": text, "number": 42, "nested": map[string]any{"ok": true}}
	out, err := Encode(value, "  ")
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	var back map[string]any
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("decode: %v (encoded: %s)", err, out)
	}
	if back["text"] != text {
		t.Fatalf("separators did not survive: %q vs %q", back["text"], text)
	}
	if back["number"] != float64(42) {
		t.Fatalf("number: %v", back["number"])
	}
}

// The indent argument is the caller choice: empty means one compact line.
func TestEncodeHonoursIndent(t *testing.T) {
	value := map[string]any{"a": 1, "b": map[string]any{"c": 2}}
	compact, err := Encode(value, "")
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if strings.Contains(string(compact), "\n  ") {
		t.Fatalf("an empty indent must not indent: %s", compact)
	}
	indented, err := Encode(value, "  ")
	if err != nil {
		t.Fatalf("indented: %v", err)
	}
	if !strings.Contains(string(indented), "\n  \"a\": 1") {
		t.Fatalf("a non-empty indent must nest with it: %s", indented)
	}
}
// HTML escaping escapes < > & into \u003c / \u003e / \u0026. Every document
// this package writes is read by Go and by the Rust-era readers, not by a
// browser, so those escapes would only make the on-disk text harder to read
// and harder to diff.
func TestEncodeDoesNotHTMLEscape(t *testing.T) {
	value := map[string]string{"toml": "a < b > c && d", "tag": "<task>"}
	out, err := Encode(value, "")
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if bytes.Contains(out, []byte("\\u003c")) || bytes.Contains(out, []byte("\\u003e")) || bytes.Contains(out, []byte("\\u0026")) {
		t.Fatalf("HTML escapes leaked into the document: %s", out)
	}
	if !strings.Contains(string(out), "a < b > c && d") {
		t.Fatalf("characters were mangled: %s", out)
	}
}

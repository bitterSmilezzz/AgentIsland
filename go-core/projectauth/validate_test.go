package projectauth

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"
)

const policyEpoch = "30000000-0000-4000-8000-000000000081"
const projectID = "30000000-0000-4000-8000-000000000082"

// Use the field order and byte-array layout emitted by the Rust store.
const rustPolicy = `{
  "format_version": 2,
  "epoch": "` + policyEpoch + `",
  "revision": 17,
  "projects": {
    "` + projectID + `": {
      "root": {
        "canonical_path": "/private/tmp/example-project",
        "platform": "macos",
        "volume_id": 4,
        "file_id": [0,0,0,0,0,0,0,9,0,0,0,0,0,0,0,0]
      },
      "enabled": true,
      "grant_version": 2,
      "history_capture_enabled": false,
      "history_policy_version": 1,
      "roles": ["planner","reviewer"]
    }
  }
}`

// TestPolicyPathsFollowTheMacContractNotTheHost keeps the recorded root honest
// across builds. filepath.IsAbs answers for the host — on Windows it rejects
// /private/tmp/example-project and accepts C:\\example, either of which would
// corrupt a policy this Mac wrote.
func TestPolicyPathsFollowTheMacContractNotTheHost(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/private/tmp/example-project", true},
		{"/", true},
		{"private/tmp/example-project", false},
		{"", false},
		{`C:\\example`, false},
		{`C:/example`, false},
	}
	for _, c := range cases {
		if got := policyPathIsAbsolute(c.path); got != c.want {
			t.Fatalf("policyPathIsAbsolute(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestDecodeProjectPolicy(t *testing.T) {
	document, err := Decode([]byte(rustPolicy), false)
	if err != nil {
		t.Fatal(err)
	}
	grant := document.Projects[projectID]
	if document.Epoch != policyEpoch || document.Revision != 17 || grant.Root == nil || grant.Root.FileID[7] != 9 || !grant.Enabled || grant.HistoryCaptureEnabled || len(grant.Roles) != 2 {
		t.Fatalf("incorrect Rust policy projection: %+v", document)
	}
	legacy := strings.ReplaceAll(rustPolicy, `"format_version": 2`, `"format_version": 1`)
	legacy = strings.Replace(legacy, `"epoch": "`+policyEpoch+`",`, "", 1)
	if _, err := Decode([]byte(legacy), false); err != ErrUnsupported {
		t.Fatalf("legacy policy admitted on anchored path: %v", err)
	}
	unanchored, err := decodeUnanchored([]byte(legacy))
	if err != nil || unanchored.FormatVersion != LegacyFormatVersion || unanchored.Revision != 17 {
		t.Fatalf("legacy policy migration read: %+v, %v", unanchored, err)
	}
}

func TestDecodeRejectsAmbiguousOrCorruptPolicy(t *testing.T) {
	cases := []struct {
		name, old, replacement string
		want                   error
	}{
		{"duplicate revision", `"revision": 17`, `"revision": 16, "revision": 17`, ErrCorrupt},
		{"duplicate project", `"` + projectID + `": {`, `"` + projectID + `": {}, "` + projectID + `": {`, ErrCorrupt},
		{"duplicate grant field", `"enabled": true`, `"enabled": false, "enabled": true`, ErrCorrupt},
		{"case variant", `"enabled": true`, `"Enabled": true`, ErrCorrupt},
		{"missing history flag", `"history_capture_enabled": false,`, "", ErrCorrupt},
		{"null history flag", `"history_capture_enabled": false`, `"history_capture_enabled": null`, ErrCorrupt},
		{"short directory id", `[0,0,0,0,0,0,0,9,0,0,0,0,0,0,0,0]`, `[0,0,0,0,0,0,0,9]`, ErrCorrupt},
		{"invalid role", `"reviewer"`, `"administrator"`, ErrCorrupt},
		{"future policy", `"format_version": 2`, `"format_version": 3`, ErrUnsupported},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := strings.Replace(rustPolicy, c.old, c.replacement, 1)
			if body == rustPolicy {
				t.Fatal("fixture mutation changed no bytes")
			}
			if _, err := Decode([]byte(body), false); err != c.want {
				t.Fatalf("decode got %v, want %v", err, c.want)
			}
		})
	}
	if _, err := Decode([]byte(rustPolicy+" {}"), false); err != ErrCorrupt {
		t.Fatalf("trailing document: %v", err)
	}
	if _, err := Decode(make([]byte, maxPolicyBytes+1), false); err != ErrCorrupt {
		t.Fatalf("oversized document: %v", err)
	}
}

func TestAnchorBindsExactPolicyAndRevision(t *testing.T) {
	body := []byte(rustPolicy)
	original := anchorRecord{FormatVersion: 1, Epoch: policyEpoch, Revision: 17, PolicyDigest: sha256.Sum256(body), Phase: anchorCommitted}
	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeAnchor(encoded)
	if err != nil || decoded != original {
		t.Fatalf("anchor round trip: %+v, %v", decoded, err)
	}
	if _, err := decoded.verifyPolicy(body); err != nil {
		t.Fatal(err)
	}
	if _, err := decoded.verifyPolicy(append(body, ' ')); err != ErrAnchorMismatch {
		t.Fatalf("rewritten policy: %v", err)
	}
	decoded.Revision--
	if _, err := decoded.verifyPolicy(body); err != ErrAnchorMismatch {
		t.Fatalf("wrong epoch or revision: %v", err)
	}
	malformed := strings.Replace(string(encoded), `"phase":"committed"`, `"phase":"pending","phase":"committed"`, 1)
	if _, err := decodeAnchor([]byte(malformed)); err != ErrAnchorMismatch {
		t.Fatalf("ambiguous anchor: %v", err)
	}
}

package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// TestFrozenFixturesAreUnchanged makes "editing a fixture is editing the
// criterion" observable. The fixtures are the only external oracle left after
// the Rust implementation was archived (ADR 0046 §4): a silent edit would make
// Go agree with a changed truth and the gate would still be green.
//
// The manifest is checked in beside the fixtures. Changing a fixture requires
// changing the manifest in the same commit, which is a visible review point.
// The regeneration path (AGENTISLAND_GATEWAY_FIXTURE_DIR) is exempt: that is
// how a future Rust toolchain would rebuild the oracle, and a pinned hash for
// a directory that does not hold the committed fixtures would be wrong.
func TestFrozenFixturesAreUnchanged(t *testing.T) {
	if override := os.Getenv("AGENTISLAND_GATEWAY_FIXTURE_DIR"); override != "" {
		t.Skip("a regenerated fixture directory is not the frozen oracle")
	}
	dir := "testdata"
	manifestPath := filepath.Join(dir, "fixture_hashes.json")
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("fixture hash manifest: %v", err)
	}
	var want map[string]string
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatalf("fixture hash manifest: %v", err)
	}
	if len(want) == 0 {
		t.Fatal("an empty manifest would certify nothing")
	}
	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		digest, ok := want[name]
		if !ok || len(digest) != 64 {
			t.Fatalf("hash for %s is not a sha256: %q", name, digest)
		}
		contents, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("fixture %s: %v", name, err)
		}
		sum := sha256.Sum256(contents)
		if got := hex.EncodeToString(sum[:]); got != digest {
			t.Fatalf("fixture %s changed: got %s, frozen %s", name, got, digest)
		}
	}
	// Also catch a new fixture that slipped in without a manifest entry: an
	// unrecorded oracle is as unreviewable as a changed one.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" || entry.Name() == "fixture_hashes.json" {
			continue
		}
		if _, ok := want[entry.Name()]; !ok {
			t.Fatalf("fixture %s is not covered by the hash manifest", entry.Name())
		}
	}
}

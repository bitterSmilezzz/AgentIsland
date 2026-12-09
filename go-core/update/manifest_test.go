package update

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func writeAsset(t *testing.T, dir, name, body string) (string, int64) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:]), int64(len(body))
}

const assetName = "AgentIsland-0.1.0-arm64.zip"

func goodManifest(t *testing.T, dir string) Manifest {
	t.Helper()
	digest, size := writeAsset(t, dir, assetName, "zip-bytes")
	return Manifest{
		Version:  "0.1.0",
		Endpoint: "https://example.com/AgentIsland/releases/latest/download/" + ManifestName,
		Platforms: []ManifestAsset{{
			Platform: "darwin", Arch: "arm64",
			Name: assetName, SHA256: digest, SizeBytes: size,
		}},
	}
}

// The endpoint name and the manifest name are the same fact written twice:
// the client asks a fixed URL and the host builds the asset name from the file.
// Spelled differently, the endpoint answers 404 forever and nothing reports it.
func TestManifestEndpointMustServeTheManifestName(t *testing.T) {
	dir := t.TempDir()
	manifest := goodManifest(t, dir)
	if err := manifest.Validate(); err != nil {
		t.Fatalf("the fixture must be valid: %v", err)
	}
	for _, endpoint := range []string{
		"https://example.com/releases/latest/download/AgentIsland-0.1.0.latest.json",
		"https://example.com/releases/latest/download/",
		"https://example.com/releases/latest/download/latest.json.bak",
	} {
		manifest.Endpoint = endpoint
		if err := manifest.Validate(); err == nil {
			t.Fatalf("endpoint %q must be refused", endpoint)
		}
	}
	// A trailing slash is the same URL, not a different one.
	manifest.Endpoint = "https://example.com/releases/latest/download/latest.json/"
	if err := manifest.Validate(); err != nil {
		t.Fatalf("a trailing slash is the same endpoint: %v", err)
	}
}

// An asset the manifest lists but that was never built is the failure a
// network check reports as 404 long after release. Here it is a problem.
func TestVerifyManifestAssetsReportsMissingExtraAndWrongBytes(t *testing.T) {
	dir := t.TempDir()
	manifest := goodManifest(t, dir)
	report, err := VerifyManifestAssets(manifest, dir)
	if err != nil || !report.OK() {
		t.Fatalf("the fixture must verify clean: %+v %v", report, err)
	}
	if len(report.Checked) != 1 || report.Checked[0] != assetName {
		t.Fatalf("checked list: %+v", report.Checked)
	}

	// Missing: the file the manifest promised is not in the directory.
	if err := os.Remove(filepath.Join(dir, assetName)); err != nil {
		t.Fatal(err)
	}
	report, err = VerifyManifestAssets(manifest, dir)
	if err != nil {
		t.Fatalf("reading a directory must not be an error here: %v", err)
	}
	if report.OK() {
		t.Fatalf("a missing asset must be reported as a problem: %+v", report)
	}
	if !strings.Contains(strings.Join(report.Problems, " | "), "is missing from") {
		t.Fatalf("missing asset must be named: %+v", report.Problems)
	}

	// Same name, same size, different bytes: only the digest can tell them apart.
	// (A size mismatch is reported first, so the two cases need different fixtures.)
	original := "zip-bytes"
	rebuilt := "ZIP-BYTES"
	if len(original) != len(rebuilt) {
		t.Fatalf("the fixture must keep the size equal: %d vs %d", len(original), len(rebuilt))
	}
	if err := os.WriteFile(filepath.Join(dir, assetName), []byte(rebuilt), 0o644); err != nil {
		t.Fatal(err)
	}
	report, _ = VerifyManifestAssets(manifest, dir)
	if !strings.Contains(strings.Join(report.Problems, " | "), "hashes to") {
		t.Fatalf("a digest mismatch must be named: %+v", report.Problems)
	}

	// A wrong size is its own sentence, not a digest verdict about bytes we did not read.
	if err := os.WriteFile(filepath.Join(dir, assetName), []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}
	report, _ = VerifyManifestAssets(manifest, dir)
	if !strings.Contains(strings.Join(report.Problems, " | "), "the manifest says") {
		t.Fatalf("a size mismatch must be named: %+v", report.Problems)
	}
	if strings.Contains(strings.Join(report.Problems, " | "), "hashes to") {
		t.Fatalf("a size mismatch must not claim a digest verdict: %+v", report.Problems)
	}

	// An artifact nobody listed: the release ships a file no client can find.
	if err := os.WriteFile(filepath.Join(dir, "AgentIsland-0.1.0-x64.zip"), []byte("stray"), 0o644); err != nil {
		t.Fatal(err)
	}
	report, _ = VerifyManifestAssets(manifest, dir)
	if !strings.Contains(strings.Join(report.Problems, " | "), "does not list") {
		t.Fatalf("an unlisted artifact must be named: %+v", report.Problems)
	}
}

// Two platform rows naming one file means one of them describes something else.
func TestManifestRefusesTwoRowsClaimingOneAsset(t *testing.T) {
	dir := t.TempDir()
	manifest := goodManifest(t, dir)
	manifest.Platforms = append(manifest.Platforms, ManifestAsset{
		Platform: "darwin", Arch: "amd64", Name: assetName,
		SHA256: manifest.Platforms[0].SHA256, SizeBytes: manifest.Platforms[0].SizeBytes,
	})
	report, _ := VerifyManifestAssets(manifest, dir)
	if !strings.Contains(strings.Join(report.Problems, " | "), "is claimed by both") {
		t.Fatalf("one file cannot serve two platform rows: %+v", report.Problems)
	}
}

// Decoding and validating are one call: a caller cannot keep an unchecked
// manifest by forgetting the second step.
func TestParseManifestValidatesAndRefusesUnknownFields(t *testing.T) {
	dir := t.TempDir()
	_, size := writeAsset(t, dir, assetName, "zip-bytes")
	sum := sha256.Sum256([]byte("zip-bytes"))
	digest := hex.EncodeToString(sum[:])
	body := `{"version":"0.1.0","endpoint":"https://example.com/latest.json","platforms":[{"platform":"darwin","arch":"arm64","name":"AgentIsland-0.1.0-arm64.zip","sha256":"` + digest + `","size_bytes":` + strconv.FormatInt(size, 10) + `}]}`
	manifest, err := ParseManifest([]byte(body))
	if err != nil {
		t.Fatalf("a well formed manifest must parse: %v", err)
	}
	if manifest.Platforms[0].SizeBytes != size {
		t.Fatalf("size round trip: %+v", manifest.Platforms[0])
	}

	good := `,"platforms":[{"platform":"darwin","arch":"arm64","name":"a.zip","sha256":"` + digest + `","size_bytes":1}]`
	for _, broken := range []struct{ name, body string }{
		{"unknown top-level key", `{"version":"0.1.0","endpoint":"https://e/latest.json","channel":"beta"` + good + `}`},
		{"no platforms", `{"version":"0.1.0","endpoint":"https://e/latest.json","platforms":[]}`},
		{"bad version", `{"version":"0.1","endpoint":"https://e/latest.json"` + good + `}`},
		{"upper-case digest", `{"version":"0.1.0","endpoint":"https://e/latest.json","platforms":[{"platform":"darwin","arch":"arm64","name":"a.zip","sha256":"` + strings.ToUpper(digest) + `","size_bytes":1}]}`},
		{"asset name with a path", `{"version":"0.1.0","endpoint":"https://e/latest.json","platforms":[{"platform":"darwin","arch":"arm64","name":"sub/a.zip","sha256":"` + digest + `","size_bytes":1}]}`},
		{"zero size", `{"version":"0.1.0","endpoint":"https://e/latest.json","platforms":[{"platform":"darwin","arch":"arm64","name":"a.zip","sha256":"` + digest + `","size_bytes":0}]}`},
		{"duplicate platform", `{"version":"0.1.0","endpoint":"https://e/latest.json","platforms":[{"platform":"darwin","arch":"arm64","name":"a.zip","sha256":"` + digest + `","size_bytes":1},{"platform":"darwin","arch":"arm64","name":"b.zip","sha256":"` + digest + `","size_bytes":1}]}`},
		{"trailing object", `{"version":"0.1.0","endpoint":"https://e/latest.json"` + good + `}{}`},
	} {
		if _, err := ParseManifest([]byte(broken.body)); err == nil {
			t.Fatalf("%s must be refused", broken.name)
		}
	}
}

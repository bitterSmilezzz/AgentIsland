package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The manifest is what the client asks for by a fixed name. Writing it from
// the built files and reading it back has to be one round trip, and a file
// swapped afterwards must be reported rather than trusted.
func TestWriteThenVerifyRoundTripsAndCatchesASwap(t *testing.T) {
	dir := t.TempDir()
	zipName := "AgentIsland-0.1.0-arm64.zip"
	dmgName := "AgentIsland-0.1.0-arm64.dmg"
	if err := os.WriteFile(filepath.Join(dir, zipName), []byte("zip-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, dmgName), []byte("dmg-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runWrite([]string{
		"-dir", dir,
		"-version", "0.1.0",
		"-endpoint", "https://example.com/releases/latest/download/latest.json",
		"-platform", "darwin/arm64=" + zipName,
		"-platform", "darwin/arm64-dmg=" + dmgName,
	}); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := runVerify([]string{"-dir", dir}); err != nil {
		t.Fatalf("verify must accept what write produced: %v", err)
	}

	// A second write would silently describe a different build: it must refuse.
	if err := runWrite([]string{"-dir", dir, "-version", "0.1.1",
		"-endpoint", "https://example.com/releases/latest/download/latest.json",
		"-platform", "darwin/arm64=" + zipName}); err == nil {
		t.Fatal("write must not overwrite an existing manifest")
	}

	// Swapping the file after the manifest was written is what the check exists for.
	if err := os.WriteFile(filepath.Join(dir, zipName), []byte("different"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runVerify([]string{"-dir", dir})
	if err == nil {
		t.Fatal("a swapped asset must fail verification")
	}
	if !strings.Contains(err.Error(), "problem") {
		t.Fatalf("the failure must say how many problems were found: %v", err)
	}
}

// A manifest naming a file that was never built fails at write time, not at
// release time months later.
func TestWriteRefusesAnAssetThatIsNotThere(t *testing.T) {
	dir := t.TempDir()
	err := runWrite([]string{"-dir", dir, "-version", "0.1.0",
		"-endpoint", "https://example.com/releases/latest/download/latest.json",
		"-platform", "darwin/arm64=missing.zip"})
	if err == nil {
		t.Fatal("a missing asset must fail write")
	}
	if !strings.Contains(err.Error(), "is not in") {
		t.Fatalf("the failure must name the directory: %v", err)
	}
}

// The endpoint is the one thing a typo makes permanently silent.
func TestWriteRefusesAnEndpointThatCannotServeTheManifest(t *testing.T) {
	dir := t.TempDir()
	name := "AgentIsland-0.1.0-arm64.zip"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("zip-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runWrite([]string{"-dir", dir, "-version", "0.1.0",
		"-endpoint", "https://example.com/releases/latest/download/AgentIsland-latest.json",
		"-platform", "darwin/arm64=" + name})
	if err == nil {
		t.Fatal("an endpoint that serves another name must be refused")
	}
}

// The flag syntax is validated before any file is read.
func TestPlatformFlagSyntaxIsChecked(t *testing.T) {
	for _, value := range []string{"darwin", "darwin/arm64", "=x.zip", "darwin/=", "darwin/arm64/extra=x.zip"} {
		var flags platformFlags
		if err := flags.Set(value); err == nil {
			t.Fatalf("%q must be refused", value)
		}
	}
	var flags platformFlags
	if err := flags.Set("darwin/arm64=AgentIsland-0.1.0-arm64.zip"); err != nil {
		t.Fatalf("a well formed flag must be accepted: %v", err)
	}
	if flags[0].os != "darwin" || flags[0].arch != "arm64" || flags[0].name != "AgentIsland-0.1.0-arm64.zip" {
		t.Fatalf("parsed entry: %+v", flags[0])
	}
}

var _ = bytes.MinRead

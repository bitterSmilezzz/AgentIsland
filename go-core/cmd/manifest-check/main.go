// Command manifest-check writes and verifies the release manifest offline.
//
// Two modes, because both halves fail silently otherwise:
//
//	manifest-check write -dir <artifacts> -version <v> -endpoint <url> -platform darwin/arm64=file.zip ...
//	manifest-check verify -dir <artifacts>
//
// `write` derives size and sha256 from the files themselves so the manifest
// cannot disagree with what was built. `verify` re-reads them.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agentisland.local/core/update"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "write":
		if err := runWrite(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "manifest-check: %v\n", err)
			os.Exit(1)
		}
	case "verify":
		if err := runVerify(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "manifest-check: %v\n", err)
			os.Exit(1)
		}
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, "usage:\n  manifest-check write -dir DIR -version V -endpoint URL -platform os/arch=NAME [-platform ...]\n  manifest-check verify -dir DIR\n")
	os.Exit(2)
}

func runWrite(args []string) error {
	set := flag.NewFlagSet("write", flag.ContinueOnError)
	dir := set.String("dir", "", "directory holding the built artifacts")
	version := set.String("version", "", "release version, semver")
	endpoint := set.String("endpoint", "", "URL the client asks for the manifest")
	platforms := platformFlags{}
	set.Var(&platforms, "platform", "os/arch=asset-name, repeatable")
	if err := set.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *version == "" || *endpoint == "" || len(platforms) == 0 {
		return fmt.Errorf("write needs -dir, -version, -endpoint and at least one -platform")
	}
	manifest := update.Manifest{Version: *version, Endpoint: *endpoint}
	for _, entry := range platforms {
		path := filepath.Join(*dir, entry.name)
		info, err := os.Lstat(path)
		if err != nil {
			return fmt.Errorf("asset %q is not in %s: %w", entry.name, *dir, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("asset %q is not a regular file", entry.name)
		}
		digest, err := hashFile(path)
		if err != nil {
			return err
		}
		manifest.Platforms = append(manifest.Platforms, update.ManifestAsset{
			Platform: entry.os, Arch: entry.arch, Name: entry.name,
			SHA256: digest, SizeBytes: info.Size(),
		})
	}
	if err := manifest.Validate(); err != nil {
		return err
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	// Refuse to overwrite: a manifest left over from an earlier version would
	// describe assets this build did not produce.
	path := filepath.Join(*dir, update.ManifestName)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("manifest already exists or cannot be created: %w", err)
	}
	defer file.Close()
	if _, err := file.Write(body); err != nil {
		return err
	}
	fmt.Printf("wrote %s (%d platforms)\n", path, len(manifest.Platforms))
	return nil
}

func runVerify(args []string) error {
	set := flag.NewFlagSet("verify", flag.ContinueOnError)
	dir := set.String("dir", "", "directory holding the manifest and its assets")
	if err := set.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return fmt.Errorf("verify needs -dir")
	}
	raw, err := os.ReadFile(filepath.Join(*dir, update.ManifestName))
	if err != nil {
		return fmt.Errorf("manifest is missing: %w", err)
	}
	manifest, err := update.ParseManifest(raw)
	if err != nil {
		return err
	}
	report, err := update.VerifyManifestAssets(manifest, *dir)
	if err != nil {
		return err
	}
	if !report.OK() {
		for _, problem := range report.Problems {
			fmt.Fprintf(os.Stderr, "manifest-check: %s\n", problem)
		}
		return fmt.Errorf("%d problem(s) with %s", len(report.Problems), update.ManifestName)
	}
	fmt.Printf("manifest ok: %s %s, %d asset(s): %s\n", update.ManifestName, manifest.Version, len(report.Checked), strings.Join(report.Checked, ", "))
	return nil
}

type platformEntry struct{ os, arch, name string }

type platformFlags []platformEntry

func (p *platformFlags) String() string { return "" }

func (p *platformFlags) Set(value string) error {
	key, name, ok := strings.Cut(value, "=")
	if !ok || key == "" || name == "" {
		return fmt.Errorf("expected os/arch=asset-name, got %q", value)
	}
	parts := strings.Split(key, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("expected os/arch=asset-name, got %q", value)
	}
	*p = append(*p, platformEntry{os: parts[0], arch: parts[1], name: name})
	return nil
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

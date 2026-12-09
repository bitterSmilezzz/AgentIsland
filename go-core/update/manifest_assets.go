package update

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ManifestReport is the outcome of checking a manifest against a directory of
// built artifacts. Problems are collected instead of failing on the first, so
// one run tells the whole story.
type ManifestReport struct {
	Checked  []string
	Problems []string
}

func (r ManifestReport) OK() bool { return len(r.Problems) == 0 }

// VerifyManifestAssets checks that every asset the manifest lists exists in
// `dir` with the size and digest the manifest claims, and that no file in `dir`
// is claimed by two entries. This is the check that would have caught the
// release that uploaded the manifest under a different name: nothing here
// touches the network, and a missing asset is a problem rather than a 404
// discovered months later.
func VerifyManifestAssets(manifest Manifest, dir string) (ManifestReport, error) {
	report := ManifestReport{}
	claimed := map[string]string{}
	for _, asset := range manifest.Platforms {
		if previous, ok := claimed[asset.Name]; ok {
			report.Problems = append(report.Problems, fmt.Sprintf("asset %q is claimed by both %s and %s", asset.Name, previous, asset.Platform+"/"+asset.Arch))
			continue
		}
		claimed[asset.Name] = asset.Platform + "/" + asset.Arch
	}
	for _, asset := range manifest.Platforms {
		path := filepath.Join(dir, asset.Name)
		info, err := os.Lstat(path)
		if err != nil {
			report.Problems = append(report.Problems, fmt.Sprintf("asset %q is missing from %s", asset.Name, dir))
			continue
		}
		if !info.Mode().IsRegular() {
			report.Problems = append(report.Problems, fmt.Sprintf("asset %q is not a regular file", asset.Name))
			continue
		}
		if info.Size() != asset.SizeBytes {
			report.Problems = append(report.Problems, fmt.Sprintf("asset %q is %d bytes, the manifest says %d", asset.Name, info.Size(), asset.SizeBytes))
			continue
		}
		digest, err := fileSHA256(path)
		if err != nil {
			report.Problems = append(report.Problems, fmt.Sprintf("asset %q could not be read: %v", asset.Name, err))
			continue
		}
		if digest != asset.SHA256 {
			report.Problems = append(report.Problems, fmt.Sprintf("asset %q hashes to %s, the manifest says %s", asset.Name, digest, asset.SHA256))
			continue
		}
		report.Checked = append(report.Checked, asset.Name)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return report, fmt.Errorf("manifests: cannot read %s: %w", dir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() {
			continue
		}
		if strings.HasSuffix(name, ".dmg") || strings.HasSuffix(name, ".zip") {
			if _, ok := claimed[name]; !ok {
				report.Problems = append(report.Problems, fmt.Sprintf("%s is a release artifact the manifest does not list", name))
			}
		}
	}
	sort.Strings(report.Checked)
	return report, nil
}

func fileSHA256(path string) (string, error) {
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

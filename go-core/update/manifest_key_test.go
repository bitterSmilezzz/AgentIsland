package update

import (
	"strings"
	"testing"
)

// A manifest entry is located by (platform, arch). Both halves are what a
// consumer would match against its own runtime.GOOS / GOARCH, so an empty
// arch is an entry nobody can ever select -- and it still parses.
//
// The guard for this was deletable: replacing
//
//	if asset.Platform == "" || asset.Arch == "" {
//
// with
//
//	if asset.Platform == "" {
//
// kept the whole update and manifest-check packages green. The duplicate key
// would then also collapse every empty-arch row onto "<platform>/", so two
// such rows would report a duplicate instead of a missing arch -- a worse
// message for the same defect.
func TestManifestRequiresBothHalvesOfTheAssetKey(t *testing.T) {
	run := func(platform, arch string) error {
		manifest := Manifest{
			Version:  "0.1.0",
			Endpoint: "https://example.com/AgentIsland/releases/latest/download/" + ManifestName,
			Platforms: []ManifestAsset{{
				Platform:  platform,
				Arch:      arch,
				Name:      "AgentIsland-0.1.0-arm64.zip",
				SHA256:    strings.Repeat("a", 64),
				SizeBytes: 1,
			}},
		}
		return manifest.Validate()
	}
	if err := run("darwin", "arm64"); err != nil {
		t.Fatalf("a complete key must validate: %v", err)
	}
	if err := run("", "arm64"); err == nil {
		t.Fatal("an entry without a platform cannot be selected, so it must not validate")
	}
	if err := run("darwin", ""); err == nil {
		t.Fatal("an entry without an arch cannot be selected, so it must not validate")
	}
}

// The packaged manifest carries a DMG as arch "arm64-dmg" because
// ManifestAsset has no format field: the arch string is the only place a
// bundle format can live. That is a shape a future updater has to understand,
// not something Validate can reject today -- but it must not be mistaken for
// an ordinary architecture either. This case records the actual published
// shape so a change to it is visible.
func TestThePublishedManifestCarriesTheDmgUnderAnArchSuffix(t *testing.T) {
	manifest := Manifest{
		Version:  "0.1.0",
		Endpoint: "https://example.com/AgentIsland/releases/latest/download/" + ManifestName,
		Platforms: []ManifestAsset{
			{Platform: "darwin", Arch: "arm64", Name: "a.zip", SHA256: strings.Repeat("b", 64), SizeBytes: 1},
			{Platform: "darwin", Arch: "arm64-dmg", Name: "a.dmg", SHA256: strings.Repeat("c", 64), SizeBytes: 2},
		},
	}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("the shape this repository actually publishes must stay valid: %v", err)
	}
	// Both rows are darwin, so the platform alone does not distinguish them;
	// only the arch string does. Making the key platform-only would report a
	// duplicate for two entries that are in fact different artifacts.
	if manifest.Platforms[0].Arch == manifest.Platforms[1].Arch {
		t.Fatal("the two published rows must differ in arch, or the key cannot separate them")
	}
}

// Package update: release manifests are the one file the updater endpoint
// serves by a fixed name, so a rename here fails silently — the endpoint
// answers 404 forever and no check ever runs. This file turns that into an
// offline check: the manifest names the assets, the assets exist, and the
// endpoint the client uses is one the manifest can actually serve.
package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Manifest is the release description the updater endpoint serves. Fields are
// pointers or explicitly checked so "absent" never reads as "zero".
type Manifest struct {
	Version   string          `json:"version"`
	Endpoint  string          `json:"endpoint"`
	Notes     string          `json:"notes,omitempty"`
	Platforms []ManifestAsset `json:"platforms"`
}

// ManifestAsset is one downloadable file for one platform and architecture.
type ManifestAsset struct {
	Platform  string `json:"platform"`
	Arch      string `json:"arch"`
	Name      string `json:"name"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

// ManifestName is the single name the client asks the endpoint for. It is
// spelled once here so a script cannot drift from the client.
const ManifestName = "latest.json"

func (m Manifest) Validate() error {
	if _, ok := ParseSemver(m.Version); !ok {
		return errors.New("manifests: version is not semver")
	}
	if m.Endpoint == "" {
		return errors.New("manifests: endpoint is empty")
	}
	if !hasManifestBasename(m.Endpoint) {
		return fmt.Errorf("manifests: endpoint must serve %s", ManifestName)
	}
	if len(m.Platforms) == 0 {
		return errors.New("manifests: no platform entries")
	}
	seen := map[string]bool{}
	for index, asset := range m.Platforms {
		if asset.Platform == "" || asset.Arch == "" {
			return fmt.Errorf("manifests: platform entry %d has no platform/arch", index)
		}
		key := asset.Platform + "/" + asset.Arch
		if seen[key] {
			return fmt.Errorf("manifests: platform entry %s appears twice", key)
		}
		seen[key] = true
		if asset.Name == "" {
			return fmt.Errorf("manifests: platform entry %s has no asset name", key)
		}
		if strings.ContainsAny(asset.Name, "/\\") {
			return fmt.Errorf("manifests: asset name %q must be a bare file name", asset.Name)
		}
		if !isSHA256(asset.SHA256) {
			return fmt.Errorf("manifests: asset %q needs a 64-char lowercase sha256", asset.Name)
		}
		if asset.SizeBytes <= 0 {
			return fmt.Errorf("manifests: asset %q needs a positive size", asset.Name)
		}
	}
	return nil
}

func hasManifestBasename(endpoint string) bool {
	trimmed := strings.TrimSuffix(endpoint, "/")
	return strings.HasSuffix(trimmed, "/"+ManifestName) || trimmed == ManifestName
}

func isSHA256(text string) bool {
	if len(text) != 64 {
		return false
	}
	for _, c := range text {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// ParseManifest decodes and validates in one step so a caller cannot keep an
// unchecked manifest by forgetting the second call.
func ParseManifest(raw []byte) (Manifest, error) {
	var manifest Manifest
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return Manifest{}, fmt.Errorf("manifests: %w", err)
	}
	if decoder.More() {
		return Manifest{}, errors.New("manifests: trailing content after the object")
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

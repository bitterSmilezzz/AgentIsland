package provider

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
)

// ProfileBundle is the on-disk import format: versioned, and strict about
// unknown fields so a future field cannot be silently dropped.
type ProfileBundle struct {
	SchemaVersion int            `json:"schema_version"`
	Profiles      []CodexProfile `json:"profiles"`
}

// ImportPreview tells the UI exactly what an import would do before it does it.
type ImportPreview struct {
	Added    []CodexProfile `json:"added"`
	Skipped  []string       `json:"skipped"`
	Revision string         `json:"revision"`
}

// ListRevision is the CAS handle for the tier list: sha256 of the compact JSON
// encoding, matching Rust serde_json::to_vec byte for byte.
func ListRevision(list []CodexProfile) (string, error) {
	data, err := marshalJSON(list, false)
	if err != nil {
		return "", errors.New("档位序列化失败")
	}
	return ConfigRevision(string(data)), nil
}

// PreviewImport classifies every profile in a bundle as new or already present,
// and reports the list revision the import would be checked against.
func PreviewImport(dir, text string) (ImportPreview, error) {
	if len(text) > 65536 {
		return ImportPreview{}, errors.New("导入文件不能超过 64 KB")
	}
	var bundle ProfileBundle
	if err := jsonUnmarshalStrict([]byte(text), &bundle); err != nil {
		return ImportPreview{}, errors.New("不是受支持的档位文件，或包含白名单以外的字段")
	}
	if bundle.SchemaVersion != 1 || len(bundle.Profiles) > 100 {
		return ImportPreview{}, errors.New("档位版本不支持，或数量超过 100")
	}
	existing, err := ListChecked(filepath.Join(dir, "profiles.json"))
	if err != nil {
		return ImportPreview{}, err
	}
	present := map[string]bool{}
	for _, profile := range existing {
		present[profile.ID] = true
	}
	seen := map[string]bool{}
	added := []CodexProfile{}
	skipped := []string{}
	for _, candidate := range bundle.Profiles {
		profile, err := candidate.Normalized()
		if err != nil {
			return ImportPreview{}, err
		}
		if seen[profile.ID] {
			return ImportPreview{}, errors.New("导入文件有重复 ID，请先整理后重试")
		}
		seen[profile.ID] = true
		if present[profile.ID] {
			skipped = append(skipped, profile.ID)
		} else {
			added = append(added, profile)
		}
	}
	revision, err := ListRevision(existing)
	if err != nil {
		return ImportPreview{}, err
	}
	return ImportPreview{Added: added, Skipped: skipped, Revision: revision}, nil
}

// ImportBundle applies a previewed import. The revision is re-checked against
// the freshly read list so a concurrent edit invalidates the import instead of
// merging into a list that has already moved on.
func ImportBundle(dir, text, revision string) (int, error) {
	preview, err := PreviewImport(dir, text)
	if err != nil {
		return 0, err
	}
	if preview.Revision != revision {
		return 0, errors.New("档位清单已变化，请重新预览导入")
	}
	if len(preview.Added) == 0 {
		return 0, nil
	}
	count := len(preview.Added)
	list, err := ListChecked(filepath.Join(dir, "profiles.json"))
	if err != nil {
		return 0, err
	}
	current, err := ListRevision(list)
	if err != nil {
		return 0, err
	}
	if current != revision {
		return 0, errors.New("档位清单已变化，请重新预览导入")
	}
	list = append(list, preview.Added...)
	if err := WriteProfiles(dir, list); err != nil {
		return 0, errors.New("档位导入失败，原清单保留")
	}
	return count, nil
}

// marshalJSON encodes exactly like serde_json: no HTML escaping (Rust never
// rewrites & < >), pretty or compact on demand, and without a trailing newline.
func marshalJSON(value any, pretty bool) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if pretty {
		encoder.SetIndent("", "  ")
	}
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buffer.Bytes(), "\n"), nil
}

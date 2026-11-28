package provider

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// WriteProfiles publishes a tier list atomically and re-reads the staged file
// before the rename: a write that cannot be parsed back is never published.
func WriteProfiles(dir string, list []CodexProfile) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "profiles.json")
	payload, err := marshalJSON(list, true)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".profiles-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(payload); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	staged, err := os.ReadFile(temp.Name())
	if err != nil {
		return err
	}
	var validated []CodexProfile
	if err := json.Unmarshal(staged, &validated); err != nil {
		return errors.New("档位文件无法回读，已保留原文件")
	}
	return os.Rename(temp.Name(), path)
}

// SaveProfile validates and upserts one tier. The stored list is always the
// checked one: a corrupt file is reported and left untouched.
func SaveProfile(dir string, candidate CodexProfile) (CodexProfile, error) {
	profile, err := candidate.Normalized()
	if err != nil {
		return CodexProfile{}, err
	}
	if err := profile.EnsureWritableProtocol(); err != nil {
		return CodexProfile{}, err
	}
	list, err := ListChecked(filepath.Join(dir, "profiles.json"))
	if err != nil {
		return CodexProfile{}, err
	}
	replaced := false
	for index := range list {
		if list[index].ID == profile.ID {
			list[index] = profile
			replaced = true
			break
		}
	}
	if !replaced {
		list = append(list, profile)
	}
	if err := WriteProfiles(dir, list); err != nil {
		return CodexProfile{}, err
	}
	return profile, nil
}

// DeleteProfile removes a tier by id. A missing id is a no-op in the Rust
// store; the wire contract keeps that behaviour instead of inventing an error.
func DeleteProfile(dir, id string) error {
	list, err := ListChecked(filepath.Join(dir, "profiles.json"))
	if err != nil {
		return err
	}
	kept := make([]CodexProfile, 0, len(list))
	for _, profile := range list {
		if profile.ID != id {
			kept = append(kept, profile)
		}
	}
	return WriteProfiles(dir, kept)
}

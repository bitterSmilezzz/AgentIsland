package chiefresource

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"agentisland.local/core/internal/wirejson"
)

// Serialize the revision check and publication across callers in this process.
var editMu sync.Mutex

func Save(path string, profile Profile, revision uint64) (Snapshot, error) {
	if err := profile.validate(); err != nil {
		return Snapshot{}, err
	}
	return edit(path, revision, func(snapshot *Snapshot) error {
		if profile.ID == "" {
			if len(snapshot.Profiles) >= maxProfiles {
				return storeError("capacity", "资源配置数量已达上限")
			}
			profile.ID = newProfileID()
			snapshot.Profiles = append(snapshot.Profiles, profile)
			return nil
		}
		index := profileIndex(snapshot.Profiles, profile.ID)
		if index < 0 {
			return missingProfile()
		}
		snapshot.Profiles[index] = profile
		return nil
	})
}

func Delete(path, id string, revision uint64) (Snapshot, error) {
	return edit(path, revision, func(snapshot *Snapshot) error {
		index := profileIndex(snapshot.Profiles, id)
		if index < 0 {
			return missingProfile()
		}
		snapshot.Profiles = slices.Delete(snapshot.Profiles, index, index+1)
		return nil
	})
}

func profileIndex(profiles []Profile, id string) int {
	return slices.IndexFunc(profiles, func(profile Profile) bool { return profile.ID == id })
}

func missingProfile() error {
	return storeError("not_found", "资源配置不存在，请刷新后重试")
}

func newProfileID() string {
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func edit(path string, revision uint64, change func(*Snapshot) error) (Snapshot, error) {
	editMu.Lock()
	defer editMu.Unlock()

	snapshot, err := Load(path)
	if err != nil {
		return Snapshot{}, err
	}
	if snapshot.Revision != revision {
		return Snapshot{}, storeError("stale_revision", "资源配置已更新，请刷新后重试")
	}
	if err := change(&snapshot); err != nil {
		return Snapshot{}, err
	}
	if snapshot.Revision == maxJSInteger {
		return Snapshot{}, storeError("capacity", "资源配置版本已达上限")
	}
	snapshot.Revision++
	if err := writeSnapshot(path, snapshot); err != nil {
		return Snapshot{}, err
	}
	return snapshot, nil
}

func writeSnapshot(path string, snapshot Snapshot) error {
	if err := snapshot.validate(); err != nil {
		return err
	}
	data, err := wirejson.Encode(snapshot, "  ")
	if err != nil {
		return storeError("io_error", "资源配置编码失败")
	}
	data = bytes.TrimSuffix(data, []byte("\n"))
	if len(data) > maxBytes {
		return storeError("capacity", "资源配置达到容量上限")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return storeError("io_error", "资源配置目录不可写")
	}
	if err := publishSnapshot(dir, path, data); err != nil {
		return storeError("io_error", "资源配置保存失败，原文件已保留")
	}
	return nil
}

func publishSnapshot(dir, path string, data []byte) error {
	file, err := os.CreateTemp(dir, ".chief-resources-*.tmp")
	if err != nil {
		return err
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if _, err := Load(staged); err != nil {
		return err
	}
	return os.Rename(staged, path)
}

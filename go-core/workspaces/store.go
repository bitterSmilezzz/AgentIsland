package workspaces

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

func (s Store) List() (List, error) {
	info, err := os.Lstat(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return List{}, errors.New("工作空间无法读取，原文件已保留")
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return List{}, errors.New("工作空间文件类型或大小不受支持，原文件已保留")
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return List{}, errors.New("工作空间无法读取")
	}
	if len(data) > maxBytes {
		return List{}, errors.New("工作空间过大，原文件已保留")
	}
	var raw struct {
		SchemaVersion *uint32      `json:"schema_version"`
		Revision      *uint64      `json:"revision"`
		Items         *[]Workspace `json:"items"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return List{}, errors.New("工作空间损坏或格式不支持，原文件已保留")
	}
	if raw.SchemaVersion == nil || raw.Revision == nil || raw.Items == nil {
		return List{}, errors.New("工作空间损坏或格式不支持，原文件已保留")
	}
	list := List{SchemaVersion: *raw.SchemaVersion, Revision: *raw.Revision, Items: *raw.Items}
	if list.Items == nil {
		list.Items = []Workspace{}
	}
	if err := validate(list); err != nil {
		return List{}, err
	}
	return list, nil
}

func (s Store) write(list List) error {
	if err := validate(list); err != nil {
		return err
	}
	if list.Items == nil {
		list.Items = []Workspace{}
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return errors.New("工作空间无法编码")
	}
	if len(data) > maxBytes {
		return errors.New("工作空间达到容量上限，未删除旧记录")
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.New("工作空间目录无法创建")
	}
	file, err := os.CreateTemp(dir, ".workspaces.*.tmp")
	if err != nil {
		return errors.New("工作空间保存失败，原文件已保留")
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return errors.New("工作空间保存失败，原文件已保留")
	}
	if err := file.Sync(); err != nil {
		return errors.New("工作空间保存失败，原文件已保留")
	}
	if err := file.Close(); err != nil {
		return errors.New("工作空间保存失败，原文件已保留")
	}
	readBack, err := os.ReadFile(staged)
	if err != nil {
		return errors.New("工作空间保存失败，原文件已保留")
	}
	var check struct {
		SchemaVersion uint32      `json:"schema_version"`
		Revision      uint64      `json:"revision"`
		Items         []Workspace `json:"items"`
	}
	if err := json.Unmarshal(readBack, &check); err != nil {
		return errors.New("工作空间保存失败，原文件已保留")
	}
	if err := validate(List{SchemaVersion: check.SchemaVersion, Revision: check.Revision, Items: check.Items}); err != nil {
		return errors.New("工作空间保存失败，原文件已保留")
	}
	if err := os.Rename(staged, s.path); err != nil {
		return errors.New("工作空间保存失败，原文件已保留")
	}
	return nil
}

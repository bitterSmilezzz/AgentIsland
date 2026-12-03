package tasks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"agentisland.local/core/prompts"
)

const artifactDownloadLimit = 10 * 1024 * 1024

// ExportArtifact saves a verified local version to the configured directory.
// Task identifiers select the content only and never become filesystem paths.
func (s WriteStore) ExportArtifact(taskID, runID, artifactID string, revision uint64, directory string) (string, error) {
	store := Store{Path: s.Path}
	data, err := store.Load()
	if err != nil {
		return "", err
	}
	ref, err := data.LocalArtifactContentRef(taskID, runID, artifactID, revision)
	if err != nil {
		return "", err
	}
	if ref == nil {
		return "", fail("source_unavailable", "来源事件产出请在来源工具中查看")
	}
	if ref.Bytes > artifactDownloadLimit {
		return "", fail("capacity", "产出正文超过 10 MiB，无法下载")
	}
	root, err := s.blobRoot()
	if err != nil {
		return "", err
	}
	body, err := (BlobStore{Root: root}).read(ref.SHA256, ref.Bytes, artifactDownloadLimit)
	if err != nil {
		return "", fail("invalid_input", err.Error())
	}
	if !utf8.Valid(body) {
		return "", fail("invalid_input", "本地产出正文格式无效，无法下载")
	}
	text := string(body)
	if prompts.KnownPrivate(text) {
		return "", fail("invalid_input", "产出正文涉及私密输入或凭据，无法下载")
	}
	if strings.TrimSpace(text) == "" {
		return "", fail("content_missing", "本地产出正文为空，无法下载")
	}
	latest, err := store.Load()
	if err != nil {
		return "", err
	}
	current, err := latest.LocalArtifactContentRef(taskID, runID, artifactID, revision)
	if err != nil {
		return "", err
	}
	if current == nil || *current != *ref {
		return "", fail("conflict", "产出已更新，请刷新后重试")
	}
	return publishArtifactDownload(directory, body)
}

func publishArtifactDownload(directory string, body []byte) (string, error) {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return "", fail("io_error", "产出导出目录不可写")
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return "", fail("io_error", "产出导出目录不可用")
	}
	staged, err := os.CreateTemp(directory, ".agentisland-artifact-*.txt")
	if err != nil {
		return "", fail("io_error", "产出导出目录不可写")
	}
	defer os.Remove(staged.Name())
	defer staged.Close()
	if _, err := staged.Write(body); err != nil {
		return "", fail("io_error", "产出写入失败")
	}
	if err := staged.Sync(); err != nil {
		return "", fail("io_error", "产出写入失败")
	}
	if err := staged.Close(); err != nil {
		return "", fail("io_error", "产出写入失败")
	}
	path := filepath.Join(directory, strings.TrimPrefix(filepath.Base(staged.Name()), "."))
	if err := os.Link(staged.Name(), path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return "", fail("conflict", "同名导出文件已存在，请重试")
		}
		return "", fail("io_error", "产出导出失败")
	}
	return path, nil
}

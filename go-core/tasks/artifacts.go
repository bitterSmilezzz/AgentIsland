package tasks

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agentisland.local/core/prompts"
)

const (
	maxContentBytes  = 4 * 1024 * 1024
	previewSoftBytes = 64 * 1024
	previewHardBytes = 256 * 1024
)

// Content is the read-only body the UI displays. The source text is never
// logged or stored in diagnostics.
type Content struct {
	Available           bool    `json:"available"`
	Text                *string `json:"text"`
	Notice              string  `json:"notice"`
	ReadAtMS            int64   `json:"read_at_ms"`
	TransientValidForMS *uint64 `json:"transient_valid_for_ms,omitempty"`
}

func unavailableContent(notice string, nowMS int64) Content {
	return Content{Available: false, Notice: notice, ReadAtMS: nowMS}
}

// LocalContent rechecks privacy, size and blank content on read: a blob that
// was safe when written can still have been created by an older build.
func LocalContent(text string, nowMS int64) Content {
	return localContent(text, nowMS, false)
}

func localContent(text string, nowMS int64, allowTruncation bool) Content {
	if prompts.KnownPrivate(text) {
		return unavailableContent("内容涉及私密输入或凭据，无法展示。", nowMS)
	}
	if len(text) > previewSoftBytes && !allowTruncation {
		return unavailableContent("内容超过显示范围，请返回任务进度重新记录。", nowMS)
	}
	if strings.TrimSpace(text) == "" {
		return unavailableContent("此本地记录没有可展示的正文。", nowMS)
	}
	if len(text) > previewSoftBytes {
		end := previewSoftBytes
		for !utf8.RuneStart(text[end]) {
			end--
		}
		preview := text[:end]
		return Content{Available: true, Text: &preview, Notice: "已截取正文前段预览。", ReadAtMS: nowMS}
	}
	return Content{Available: true, Text: &text, Notice: "本地保存 · 只读查看。", ReadAtMS: nowMS}
}

// LocalArtifactContentRef resolves an artifact that belongs to this exact
// task and run. Source-event artifacts return nil: their body lives in the
// source tool, not in our blob store.
func (d Data) LocalArtifactContentRef(taskID, runID, artifactID string, revision uint64) (*LocalArtifactContentRef, error) {
	if d.Revision != revision {
		return nil, fail("conflict", "任务已更新，请刷新后重试")
	}
	taskFound := false
	for _, task := range d.Tasks {
		if task.ID == taskID {
			taskFound = true
			break
		}
	}
	if !taskFound {
		return nil, fail("not_found", "任务不存在")
	}
	runFound := false
	for _, run := range d.Runs {
		if run.ID == runID && run.TaskID == taskID {
			runFound = true
			break
		}
	}
	if !runFound {
		return nil, fail("source_mismatch", "运行记录不属于所选任务")
	}
	for _, artifact := range d.Artifacts {
		if artifact.ID != artifactID {
			continue
		}
		if artifact.RunID != runID {
			return nil, fail("source_mismatch", "产出引用不属于所选运行")
		}
		if artifact.EventRef != nil {
			return nil, nil
		}
		if artifact.LocalContent == nil {
			return nil, fail("content_missing", "这条本地记录没有保存正文")
		}
		value := *artifact.LocalContent
		return &value, nil
	}
	return nil, fail("not_found", "产出引用不存在")
}

// BlobStore reads immutable content-addressed bodies. The root is never
// taken from the webview: the desktop preview derives it from --tasks-store.
type BlobStore struct{ Root string }

func (s BlobStore) validRoot() bool {
	info, err := os.Lstat(s.Root)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

// Preview verifies the whole eligible body before returning a bounded UTF-8 prefix.
func (s BlobStore) Preview(ref LocalArtifactContentRef, nowMS int64) (Content, error) {
	if ref.Bytes > previewHardBytes {
		return unavailableContent("内容超过 256 KiB，无法预览。", nowMS), nil
	}
	body, err := s.Read(ref.SHA256, ref.Bytes)
	if err != nil {
		return Content{}, err
	}
	if !utf8.Valid(body) {
		return Content{}, errors.New("本地产出正文格式无效，未展示内容。")
	}
	return localContent(string(body), nowMS, true), nil
}

// Read verifies the digest and byte count recorded in tasks.v1.json before
// handing any bytes back. A mismatch is corruption, not an empty document.
func (s BlobStore) Read(digest string, expectedBytes int64) ([]byte, error) {
	return s.read(digest, expectedBytes, maxContentBytes)
}

func (s BlobStore) read(digest string, expectedBytes, limit int64) ([]byte, error) {
	if len(digest) != 64 || !lowercaseHexDigest(digest) || expectedBytes < 0 || expectedBytes > limit {
		return nil, errors.New("本地产出正文完整性校验失败")
	}
	if !s.validRoot() {
		return nil, errors.New("本地产出正文存储不可用")
	}
	path := filepath.Join(s.Root, digest+".blob")
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("本地产出正文不存在")
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > limit {
		return nil, errors.New("本地产出正文存储不可用")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("本地产出正文不可读")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != expectedBytes {
		return nil, errors.New("本地产出正文完整性校验失败")
	}
	bytes, err := io.ReadAll(io.LimitReader(file, expectedBytes+1))
	if err != nil || int64(len(bytes)) != expectedBytes {
		return nil, errors.New("本地产出正文完整性校验失败")
	}
	sum := sha256.Sum256(bytes)
	if hex.EncodeToString(sum[:]) != digest {
		return nil, errors.New("本地产出正文完整性校验失败")
	}
	if !s.validRoot() {
		return nil, errors.New("本地产出正文存储不可用")
	}
	return bytes, nil
}

// NowMS keeps the read timestamp at the boundary so tests can pin it.
func NowMS() int64 { return time.Now().UnixMilli() }

package tasks

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalContentRechecksPrivacySizeAndBlank(t *testing.T) {
	readable := LocalContent("仅供本地查看", 1234)
	if !readable.Available || readable.Text == nil || *readable.Text != "仅供本地查看" {
		t.Fatalf("readable: %+v", readable)
	}
	if readable.Notice != "本地保存 · 只读查看。" || readable.ReadAtMS != 1234 {
		t.Fatalf("notice/timestamp: %+v", readable)
	}
	for _, text := range []string{"  ", "api_key=abcdefghijklmnopqrstuvwxyz", strings.Repeat("x", 64*1024+1)} {
		if got := LocalContent(text, 1234); got.Available || got.Text != nil {
			t.Fatalf("unsafe body became available: %+v", got)
		}
	}
}

func TestBlobStoreVerifiesDigestAndFileType(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "task-artifact-content")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	body := []byte("本地产出正文\n第二行\n")
	sum := sha256.Sum256(body)
	digest := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(root, digest+".blob"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	store := BlobStore{Root: root}
	got, err := store.Read(digest, int64(len(body)))
	if err != nil || string(got) != string(body) {
		t.Fatalf("read: %q %v", got, err)
	}
	if _, err := store.Read(digest, int64(len(body))+1); err == nil || !strings.Contains(err.Error(), "完整性") {
		t.Fatalf("length mismatch accepted: %v", err)
	}
	if _, err := store.Read(strings.Repeat("a", 64), int64(len(body))); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("missing blob accepted: %v", err)
	}
	if _, err := store.Read(digest, int64(len(body))*2+1); err == nil || !strings.Contains(err.Error(), "完整性") {
		t.Fatalf("oversized expectation accepted: %v", err)
	}
}

func TestLocalArtifactContentRefChecksOwnership(t *testing.T) {
	data := Default()
	data.Revision = 4
	data.Tasks = []Task{{ID: "t1", Title: "任务"}}
	data.Runs = []Run{{ID: "r1", TaskID: "t1", Status: "ready"}}
	local := LocalArtifactContentRef{SHA256: strings.Repeat("b", 64), Bytes: 7}
	data.Artifacts = []Artifact{{ID: "a1", RunID: "r1", Title: "产出", Revision: 1, LocalContent: &local}}
	ref, err := data.LocalArtifactContentRef("t1", "r1", "a1", 3)
	if err == nil || !strings.Contains(err.Error(), "已更新") {
		t.Fatalf("stale revision accepted: %v", err)
	}
	if _, err := data.LocalArtifactContentRef("t1", "other", "a1", 4); err == nil || !strings.Contains(err.Error(), "运行记录") {
		t.Fatalf("foreign run accepted: %v", err)
	}
	ref, err = data.LocalArtifactContentRef("t1", "r1", "a1", 4)
	if err != nil || ref == nil || ref.Bytes != 7 {
		t.Fatalf("valid ref: %+v %v", ref, err)
	}
	eventID := strings.Repeat("c", 64)
	data.Artifacts[0].EventRef = &eventID
	ref, err = data.LocalArtifactContentRef("t1", "r1", "a1", 4)
	if err != nil || ref != nil {
		t.Fatalf("source-event artifact must stay on its own path: %+v %v", ref, err)
	}
}

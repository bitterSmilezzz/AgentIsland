package tasks

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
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

func TestNewArtifactBodyLimit(t *testing.T) {
	const maxBytes = 64 * 1024
	body := strings.Repeat("字", maxBytes/3) + "a"
	oversized := body + "b"
	for _, mode := range []string{"progress", "new version"} {
		t.Run(mode, func(t *testing.T) {
			store := WriteStore{Path: filepath.Join(t.TempDir(), "tasks.v1.json")}
			data, err := store.Create("任务", nil, 0, 1)
			if err != nil {
				t.Fatal(err)
			}
			taskID, title := data.Tasks[0].ID, "产出"
			record := func(text string) (Data, error) {
				return store.RecordProgress(taskID, "ready", nil, &title, &text, data.Revision, 2)
			}
			if mode == "new version" {
				data, err = record("初稿")
				if err != nil {
					t.Fatal(err)
				}
				artifactID := data.Artifacts[0].ID
				record = func(text string) (Data, error) {
					return store.RecordArtifactVersion(taskID, artifactID, title, text, data.Revision, 3)
				}
			}
			accepted, err := record(body)
			if err != nil {
				t.Fatalf("64 KiB body rejected: %v", err)
			}
			data = accepted
			before, err := os.ReadFile(store.Path)
			if err != nil {
				t.Fatal(err)
			}
			var capacity Error
			if _, err := record(oversized); !errors.As(err, &capacity) || capacity.Code != "capacity" {
				t.Fatalf("64 KiB + 1 byte must be rejected with capacity, got %v", err)
			}
			after, err := os.ReadFile(store.Path)
			if err != nil || string(after) != string(before) {
				t.Fatalf("rejected write changed the task document: %v", err)
			}
			root, err := store.blobRoot()
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256([]byte(oversized))
			if _, err := os.Stat(filepath.Join(root, hex.EncodeToString(digest[:])+".blob")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected write left an oversized blob: %v", err)
			}
		})
	}
}

func TestLegacyArtifactBodySurvivesTaskEdit(t *testing.T) {
	store := WriteStore{Path: filepath.Join(t.TempDir(), "tasks.v1.json")}
	data, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	taskID, title, smallBody := data.Tasks[0].ID, "产出", "初稿"
	data, err = store.RecordProgress(taskID, "ready", nil, &title, &smallBody, data.Revision, 2)
	if err != nil {
		t.Fatal(err)
	}
	root, err := store.blobRoot()
	if err != nil {
		t.Fatal(err)
	}
	// A previously accepted body above the authoring limit remains on disk.
	legacyBody := strings.Repeat("x", 64*1024+1)
	ref, err := putBlob(root, []byte(legacyBody), 0)
	if err != nil {
		t.Fatal(err)
	}
	data.Artifacts[0].LocalContent = &ref
	payload, err := marshalDocument(&data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.Path, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatalf("could not load the previous task document: %v", err)
	}
	updated, err := store.Update(taskID, "任务新名称", nil, loaded.Revision, 3)
	if err != nil {
		t.Fatalf("legacy artifact blocked task edit: %v", err)
	}
	if updated.Tasks[0].Title != "任务新名称" || *updated.Artifacts[0].LocalContent != ref {
		t.Fatal("task edit did not preserve the legacy artifact reference")
	}
	body, err := (BlobStore{Root: root}).Read(ref.SHA256, ref.Bytes)
	if err != nil || string(body) != legacyBody {
		t.Fatalf("task edit did not preserve the legacy artifact bytes: %v", err)
	}
}

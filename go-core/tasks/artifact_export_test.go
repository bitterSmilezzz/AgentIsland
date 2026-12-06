package tasks

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// exportFixture records one artifact version and returns what ExportArtifact
// needs. Every case starts here so the refusals are exercised through the same
// entry the desktop download button uses (go-desktop/internal/uiassets/ui.go
// calls exactly this method).
//
// The run id comes from the stored data rather than being invented: ExportArtifact
// refuses a run that does not belong to the task, and a made-up id would make
// every case fail for that reason instead of the one under test.
func exportFixture(t *testing.T, body string) (WriteStore, string, string, string, uint64) {
	t.Helper()
	store := WriteStore{Path: filepath.Join(t.TempDir(), "tasks.v1.json")}
	data, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	taskID := data.Tasks[0].ID
	title := "产出"
	data, err = store.RecordProgress(taskID, "ready", nil, &title, &body, data.Revision, 2)
	if err != nil {
		t.Fatal(err)
	}
	data, err = (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Runs) == 0 || len(data.Artifacts) == 0 {
		t.Fatalf("fixture must create a run and an artifact: %d runs, %d artifacts", len(data.Runs), len(data.Artifacts))
	}
	return store, taskID, data.Runs[0].ID, data.Artifacts[0].ID, data.Revision
}

// TestExportArtifactWritesTheBodyAndKeepsTheDirectoryPrivate pins the success
// path. Without it every refusal below could be satisfied by an implementation
// that refuses everything.
func TestExportArtifactWritesTheBodyAndKeepsTheDirectoryPrivate(t *testing.T) {
	store, taskID, runID, artifactID, revision := exportFixture(t, "本地产出正文")
	dir := filepath.Join(t.TempDir(), "exports")
	path, err := store.ExportArtifact(taskID, runID, artifactID, revision, dir)
	if err != nil {
		t.Fatalf("a readable artifact must export: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil || string(body) != "本地产出正文" {
		t.Fatalf("exported bytes: %q %v", body, err)
	}
	// Windows FileMode carries no group/other bits, so the permission half is
	// asserted only where the mode means something. The directory is still
	// created with 0o700 there; there is simply no readout to check it against.
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("the export directory must be private to the user: %v %v", info, err)
		}
	}
}

// TestExportArtifactRefusesAnUnknownArtifact keeps the lookup honest: an id that
// never existed must be refused rather than producing an empty file the user
// would read as an empty artifact.
func TestExportArtifactRefusesAnUnknownArtifact(t *testing.T) {
	store, taskID, runID, _, revision := exportFixture(t, "本地产出正文")
	dir := filepath.Join(t.TempDir(), "exports")
	_, err := store.ExportArtifact(taskID, runID, "30000000-0000-4000-8000-0000000000ff", revision, dir)
	var refusal Error
	if !errors.As(err, &refusal) {
		t.Fatalf("an unknown artifact must be refused with a code, got %v", err)
	}
}

// TestExportArtifactRefusesASymlinkedDirectory pins the publish guard: a
// directory that is a link is refused, because writing through it would place
// the artifact somewhere the user did not choose.
func TestExportArtifactRefusesASymlinkedDirectory(t *testing.T) {
	store, taskID, runID, artifactID, revision := exportFixture(t, "本地产出正文")
	real := filepath.Join(t.TempDir(), "real")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable on this platform: %v", err)
	}
	_, err := store.ExportArtifact(taskID, runID, artifactID, revision, link)
	var refusal Error
	if !errors.As(err, &refusal) || refusal.Code != "io_error" {
		t.Fatalf("a symlinked export directory must be refused, got %v", err)
	}
}

package tasks

import (
	"os"
	"testing"
)

// versionFixture writes two versions of one logical artifact so a restore has
// a past version to go back to. The returned artifact id is the second version.
func versionFixture(t *testing.T) (WriteStore, Data, string, string) {
	t.Helper()
	store := WriteStore{Path: t.TempDir() + "/tasks.v1.json"}
	data, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	taskID, title := data.Tasks[0].ID, "方案"
	data, err = store.RecordProgress(taskID, "ready", nil, &title, ptr("第一版"), data.Revision, 2)
	if err != nil {
		t.Fatal(err)
	}
	firstID := data.Artifacts[0].ID
	data, err = store.RecordArtifactVersion(taskID, firstID, title, "第二版", data.Revision, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Artifacts) != 2 {
		t.Fatalf("the fixture needs two versions: %+v", data.Artifacts)
	}
	return store, data, taskID, firstID
}

func ptr(text string) *string { return &text }

// Restoring an old version is a new version, not a rewind: the chain keeps
// every revision so a comparison afterwards still shows what changed. The
// restored body has to be the exact bytes that were stored, read back through
// the digest check rather than copied from the document.
func TestRestoreArtifactVersionAppendsTheOldBody(t *testing.T) {
	store, data, taskID, firstID := versionFixture(t)
	restored, err := store.RestoreArtifactVersion(taskID, firstID, data.Revision, 4)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if len(restored.Artifacts) != 3 {
		t.Fatalf("a restore appends one version: %+v", restored.Artifacts)
	}
	latest := restored.Artifacts[2]
	if latest.Revision != 3 || latest.LogicalID == nil || *latest.LogicalID != firstID {
		t.Fatalf("the restored copy joins the chain at the next revision: %+v", latest)
	}
	if latest.LocalContent == nil {
		t.Fatal("the restored copy must carry the body reference")
	}
	root, err := store.blobRoot()
	if err != nil {
		t.Fatal(err)
	}
	body, err := (BlobStore{Root: root}).Read(latest.LocalContent.SHA256, latest.LocalContent.Bytes)
	if err != nil {
		t.Fatalf("the restored body must be readable: %v", err)
	}
	if string(body) != "第一版" {
		t.Fatalf("the restored body is the stored one, got %q", string(body))
	}
	stored, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Artifacts) != 3 || stored.Artifacts[2].Revision != 3 {
		t.Fatalf("the restore must reach the file: %+v", stored.Artifacts)
	}
}

// The refusals a restore actually hits: the document moved on, the body is
// gone, or the artifact belongs to another task. Each leaves the file alone.
func TestRestoreArtifactVersionRefusesWithoutTouchingTheDocument(t *testing.T) {
	store, data, taskID, firstID := versionFixture(t)
	before := readDocument(t, store.Path)
	// The revision check is the first line, so a stale caller must be told the
	// document moved and not be handed a version it did not read. Asserting the
	// sentence, not just the code, keeps it apart from the later not_found path.
	if _, err := store.RestoreArtifactVersion(taskID, firstID, data.Revision-1, 4); checklistCode(err) != "stale_revision" {
		t.Fatalf("stale revision: got %v, want stale_revision", err)
	}
	// With the revision check gone this call would succeed and append a version,
	// so the byte comparison below is what makes the mutation visible.
	if _, err := store.RestoreArtifactVersion(taskID, "00000000-0000-0000-0000-000000000000", data.Revision-1, 4); checklistCode(err) != "stale_revision" {
		t.Fatalf("a stale revision with an unknown artifact: got %v, want stale_revision", err)
	}
	if _, err := store.RestoreArtifactVersion(taskID, "00000000-0000-0000-0000-000000000000", data.Revision, 4); checklistCode(err) != "not_found" {
		t.Fatalf("unknown artifact: got %v, want not_found", err)
	}
	if _, err := store.RestoreArtifactVersion("00000000-0000-0000-0000-000000000001", firstID, data.Revision, 4); checklistCode(err) != "not_found" {
		t.Fatalf("unknown task: got %v, want not_found", err)
	}
	if after := readDocument(t, store.Path); after != before {
		t.Fatalf("a refusal must leave the document byte-identical:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}

	root, err := store.blobRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RestoreArtifactVersion(taskID, firstID, data.Revision, 5); checklistCode(err) != "io_error" {
		t.Fatalf("a missing body store: got %v, want io_error", err)
	}
	if after := readDocument(t, store.Path); after != before {
		t.Fatalf("a failed body read must not write a version\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
}

// An archived task is read-only on purpose. A restore is an authored write, so
// it has to be refused with the same sentence the progress form uses, instead
// of quietly adding a version to a task the user put away.
func TestRestoreRefusesAnArchivedTask(t *testing.T) {
	store, data, taskID, firstID := versionFixture(t)
	archived, err := store.Archive(taskID, true, data.Revision, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RestoreArtifactVersion(taskID, firstID, archived.Revision, 6); checklistCode(err) != "invalid_input" {
		t.Fatalf("an archived task: got %v, want invalid_input", err)
	}
	stored, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Artifacts) != 2 {
		t.Fatalf("a refused restore must not add a version: %+v", stored.Artifacts)
	}
}

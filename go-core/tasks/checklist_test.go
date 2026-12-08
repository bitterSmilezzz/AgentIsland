package tasks

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// checklistFixture builds the smallest document a checklist write can run on:
// one task, one run, and one local artifact whose body is on disk. Both
// checklist commands refuse an artifact without a local body, so the fixture
// has to reach that state through the ordinary progress write.
func checklistFixture(t *testing.T) (WriteStore, Data, string, string) {
	t.Helper()
	store := WriteStore{Path: filepath.Join(t.TempDir(), "tasks.v1.json")}
	data, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	taskID, title, body := data.Tasks[0].ID, "产出", "初稿正文"
	data, err = store.RecordProgress(taskID, "ready", nil, &title, &body, data.Revision, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Artifacts) != 1 || data.Artifacts[0].LocalContent == nil {
		t.Fatalf("fixture needs exactly one local artifact: %+v", data.Artifacts)
	}
	return store, data, taskID, data.Artifacts[0].ID
}

func checklistCode(err error) string {
	var taskErr Error
	if errors.As(err, &taskErr) {
		return taskErr.Code
	}
	return ""
}

func readDocument(t *testing.T, path string) string {
	t.Helper()
	on, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(on)
}

// The interface shows a fresh checklist row as 待验. That is only true because
// ChecklistAdd writes the status itself instead of trusting a caller value, so
// the run and the task both get a new revision in the same write.
func TestChecklistAddStartsPendingAndAdvancesBothOwners(t *testing.T) {
	store, data, taskID, artifactID := checklistFixture(t)
	before := readDocument(t, store.Path)
	updated, err := store.ChecklistAdd(taskID, artifactID, "  核对日志  ", data.Revision, 3)
	if err != nil {
		t.Fatalf("checklist add: %v", err)
	}
	artifact := updated.Artifacts[0]
	if artifact.Checklist == nil || len(artifact.Checklist.Items) != 1 {
		t.Fatalf("the item must be stored on the artifact: %+v", artifact.Checklist)
	}
	item := artifact.Checklist.Items[0]
	if item.Title != "核对日志" || item.Status != "pending" || !validUUID(item.ID) {
		t.Fatalf("a new item is trimmed, pending, and carries a UUID: %+v", item)
	}
	if updated.Revision != data.Revision+1 {
		t.Fatalf("the document revision must advance: %d -> %d", data.Revision, updated.Revision)
	}
	stored, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Artifacts[0].Checklist.Items) != 1 || stored.Artifacts[0].Checklist.Items[0].Status != "pending" {
		t.Fatalf("the item must reach the file: %+v", stored.Artifacts[0].Checklist)
	}
	if stored.Tasks[0].Revision != data.Tasks[0].Revision+1 || stored.Runs[0].Revision != data.Runs[0].Revision+1 {
		t.Fatalf("adding an item touches both the task and its run: task=%d run=%d", stored.Tasks[0].Revision, stored.Runs[0].Revision)
	}
	if stored.Tasks[0].UpdatedMS != 3 {
		t.Fatalf("the task must record the write time: %d", stored.Tasks[0].UpdatedMS)
	}
	_ = before
}

// Owner may say "✓" and I might like "done", but the stored value is read back
// by the interface and by every later validation pass. Only the three names
// the archived CheckStatus enum accepts may be written; anything else has to be
// refused before the document is touched.
func TestChecklistMarkOnlyAcceptsTheThreeKnownStatuses(t *testing.T) {
	store, data, taskID, artifactID := checklistFixture(t)
	data, err := store.ChecklistAdd(taskID, artifactID, "核对日志", data.Revision, 3)
	if err != nil {
		t.Fatalf("checklist add: %v", err)
	}
	itemID := data.Artifacts[0].Checklist.Items[0].ID
	for _, status := range []string{"pending", "passed", "failed"} {
		marked, err := store.ChecklistMark(taskID, artifactID, itemID, status, data.Revision, 4)
		if err != nil {
			t.Fatalf("%q must be accepted: %v", status, err)
		}
		data = marked
	}
	stored, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := stored.Artifacts[0].Checklist.Items[0].Status; got != "failed" {
		t.Fatalf("the last accepted status must reach the file, got %q", got)
	}

	before := readDocument(t, store.Path)
	for _, status := range []string{"", "Pending", "pending ", " passed", "passed!", "skipped", "done", "待验"} {
		if _, err := store.ChecklistMark(taskID, artifactID, itemID, status, data.Revision, 5); checklistCode(err) != "invalid_input" {
			t.Fatalf("status %q: got %v, want invalid_input", status, err)
		}
	}
	if after := readDocument(t, store.Path); after != before {
		t.Fatalf("a refused status must not change the document:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
	stored, err = (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := stored.Artifacts[0].Checklist.Items[0].Status; got != "failed" {
		t.Fatalf("a refused status must not overwrite the last good one, got %q", got)
	}
}

// The rest of the refusal ladder: an unknown task, an unknown artifact, a
// missing item, a source-event artifact, and an archived task. Each has its own
// code, because "refresh" and "restore the task first" are different actions.
func TestChecklistRefusalsAreDistinctAndLeaveTheDocumentAlone(t *testing.T) {
	store, data, taskID, artifactID := checklistFixture(t)
	data, err := store.ChecklistAdd(taskID, artifactID, "核对日志", data.Revision, 3)
	if err != nil {
		t.Fatalf("checklist add: %v", err)
	}
	itemID := data.Artifacts[0].Checklist.Items[0].ID
	before := readDocument(t, store.Path)
	if _, err := store.ChecklistAdd("00000000-0000-0000-0000-000000000000", artifactID, "项", data.Revision, 4); checklistCode(err) != "not_found" {
		t.Fatalf("unknown task: got %v, want not_found", err)
	}
	if _, err := store.ChecklistAdd(taskID, "00000000-0000-0000-0000-000000000001", "项", data.Revision, 4); checklistCode(err) != "not_found" {
		t.Fatalf("unknown artifact: got %v, want not_found", err)
	}
	if _, err := store.ChecklistMark(taskID, artifactID, "00000000-0000-0000-0000-000000000002", "passed", data.Revision, 4); checklistCode(err) != "not_found" {
		t.Fatalf("unknown item: got %v, want not_found", err)
	}
	if _, err := store.ChecklistAdd(taskID, artifactID, "   ", data.Revision, 4); checklistCode(err) != "invalid_input" {
		t.Fatalf("blank title: got %v, want invalid_input", err)
	}
	if _, err := store.ChecklistAdd(taskID, artifactID, "sk-"+strings.Repeat("a", 32), data.Revision, 4); checklistCode(err) != "invalid_input" {
		t.Fatalf("credential-shaped title: got %v, want invalid_input", err)
	}
	if _, err := store.ChecklistMark(taskID, artifactID, itemID, "passed", data.Revision-1, 4); checklistCode(err) != "stale_revision" {
		t.Fatalf("stale revision: got %v, want stale_revision", err)
	}
	if after := readDocument(t, store.Path); after != before {
		t.Fatalf("every refusal must leave the document byte-identical:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
	archived, err := store.Archive(taskID, true, data.Revision, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ChecklistAdd(taskID, artifactID, "项", archived.Revision, 6); checklistCode(err) != "invalid_input" {
		t.Fatalf("archived task: got %v, want invalid_input", err)
	}
	if _, err := store.ChecklistMark(taskID, artifactID, itemID, "passed", archived.Revision, 6); checklistCode(err) != "invalid_input" {
		t.Fatalf("archived task mark: got %v, want invalid_input", err)
	}
}

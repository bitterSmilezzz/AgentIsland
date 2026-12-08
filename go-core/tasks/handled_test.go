package tasks

import (
	"testing"
)

// handledFixture reaches the state the island acts on: one task, one run
// waiting at a human gate, and the gate the interface offers to mark handled.
func handledFixture(t *testing.T) (WriteStore, Data, string, string, string) {
	t.Helper()
	store := WriteStore{Path: t.TempDir() + "/tasks.v1.json"}
	data, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	taskID, kind := data.Tasks[0].ID, "plan_approval"
	data, err = store.RecordProgress(taskID, "waiting", &kind, nil, nil, data.Revision, 2)
	if err != nil {
		t.Fatalf("record a human gate: %v", err)
	}
	if len(data.Attentions) != 1 || data.Attentions[0].State != "open" {
		t.Fatalf("fixture needs one open attention: %+v", data.Attentions)
	}
	runID := data.Attentions[0].RunID
	return store, data, taskID, runID, data.Attentions[0].ID
}

// Marking an item handled is a manual resolution, not an approval. The run
// leaves "waiting" so the island stops offering the gate, but nothing here
// may claim the source was accepted.
func TestHandledResolvesTheGateAndRequeuesTheRun(t *testing.T) {
	store, data, taskID, runID, attentionID := handledFixture(t)
	taskRevision, runRevision := data.Tasks[0].Revision, data.Runs[0].Revision
	updated, err := store.Handled(taskID, runID, attentionID, data.Revision, 3)
	if err != nil {
		t.Fatalf("mark handled: %v", err)
	}
	if len(updated.Attentions) != 1 {
		t.Fatalf("handled must keep the record, not drop it: %+v", updated.Attentions)
	}
	attention := updated.Attentions[0]
	if attention.State != "resolved" || !attention.ManualResolution {
		t.Fatalf("a manual resolution is recorded as such: %+v", attention)
	}
	if updated.Runs[0].Status != "queued" {
		t.Fatalf("a waiting run leaves the gate to queued, got %q", updated.Runs[0].Status)
	}
	if updated.Runs[0].Status == "accepted" || updated.Runs[0].Status == "ready" {
		t.Fatalf("marking handled must never claim the source approved the gate: %q", updated.Runs[0].Status)
	}
	if updated.Tasks[0].Revision != taskRevision+1 || updated.Runs[0].Revision != runRevision+1 {
		t.Fatalf("both owners advance: task %d->%d run %d->%d", taskRevision, updated.Tasks[0].Revision, runRevision, updated.Runs[0].Revision)
	}
	if updated.Tasks[0].UpdatedMS != 3 {
		t.Fatalf("the task records the write time: %d", updated.Tasks[0].UpdatedMS)
	}
	stored, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Attentions[0].State != "resolved" || !stored.Attentions[0].ManualResolution || stored.Runs[0].Status != "queued" {
		t.Fatalf("the resolution must reach the file: %+v %+v", stored.Attentions[0], stored.Runs[0])
	}
	summary := Summarize(stored)
	if summary.Total != 0 {
		t.Fatalf("a resolved gate must leave the island count, got %d", summary.Total)
	}
}

// A second click on the same gate is the common case: the user is not sure the
// first one landed. It must be refused as already handled, not silently
// re-applied and not treated as a missing record.
func TestHandledRefusesASecondClickAndAStaleSource(t *testing.T) {
	store, data, taskID, runID, attentionID := handledFixture(t)
	if _, err := store.Handled(taskID, runID, attentionID, data.Revision, 3); err != nil {
		t.Fatalf("first click: %v", err)
	}
	stale, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Handled(taskID, runID, attentionID, stale.Revision, 4); checklistCode(err) != "source_expired" {
		t.Fatalf("second click: got %v, want source_expired", err)
	}
	if _, err := store.Handled(taskID, "00000000-0000-0000-0000-000000000000", attentionID, stale.Revision, 4); checklistCode(err) != "source_expired" {
		t.Fatalf("a run that is no longer current: got %v, want source_expired", err)
	}
	if _, err := store.Handled(taskID, runID, "00000000-0000-0000-0000-000000000001", stale.Revision, 4); checklistCode(err) != "not_found" {
		t.Fatalf("an unknown attention: got %v, want not_found", err)
	}
	if _, err := store.Handled(taskID, runID, attentionID, stale.Revision-1, 4); checklistCode(err) != "stale_revision" {
		t.Fatalf("a stale revision: got %v, want stale_revision", err)
	}
}

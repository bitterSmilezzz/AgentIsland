package tasks

import (
	"path/filepath"
	"testing"
)

// boardFixture puts one task on the board in a chosen column.
func boardFixture(t *testing.T, status string) (WriteStore, Data, string) {
	t.Helper()
	store := WriteStore{Path: filepath.Join(t.TempDir(), "tasks.v1.json")}
	data, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if status != "" {
		taskID := data.Tasks[0].ID
		data, err = store.RecordProgress(taskID, status, nil, nil, nil, data.Revision, 2)
		if err != nil {
			t.Fatalf("record %q: %v", status, err)
		}
	}
	return store, data, data.Tasks[0].ID
}

// Dragging a card is a local progress edit, never an approval of the source
// operation. The interface says so on the board, and this is the one path that
// would let a drop do it, so it is refused before the document is even read.
func TestBoardChangeStatusRefusesAcceptingFromADrop(t *testing.T) {
	store, data, taskID := boardFixture(t, "ready")
	before := readDocument(t, store.Path)
	if _, err := store.BoardChangeStatus(taskID, ColumnFinished, ColumnFinished, "accepted", nil, data.Revision, 3); taskCode(err) != "invalid_input" {
		t.Fatalf("a drop must not mark the source accepted: %v", err)
	}
	if after := readDocument(t, store.Path); after != before {
		t.Fatalf("a refused drop must not change the document:\n%s\n%s", before, after)
	}
}

// A drop within the same column is not a write. The command is called on every
// mouse-up, so treating it as a write would bump the revision on a stray click
// and make the next legitimate drag stale.
func TestBoardChangeStatusTreatsASameColumnDropAsANoop(t *testing.T) {
	store, data, taskID := boardFixture(t, "running")
	before := readDocument(t, store.Path)
	returned, err := store.BoardChangeStatus(taskID, ColumnRunning, ColumnRunning, "running", nil, data.Revision, 3)
	if err != nil {
		t.Fatalf("a same-column drop reports the unchanged document: %v", err)
	}
	if returned.Revision != data.Revision {
		t.Fatalf("a noop must not advance the revision: %d -> %d", data.Revision, returned.Revision)
	}
	if after := readDocument(t, store.Path); after != before {
		t.Fatalf("a noop must not write:\n%s\n%s", before, after)
	}
	// A write here would still leave the column and the status unchanged, so the
	// revision counters are what make the mutation visible.
	stored, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Revision != data.Revision || stored.Tasks[0].Revision != data.Tasks[0].Revision || stored.Runs[0].Revision != data.Runs[0].Revision {
		t.Fatalf("a noop must not advance any revision: doc %d->%d task %d->%d run %d->%d",
			data.Revision, stored.Revision, data.Tasks[0].Revision, stored.Tasks[0].Revision, data.Runs[0].Revision, stored.Runs[0].Revision)
	}
	// Known limitation, measured rather than assumed: deleting the errNoop
	// short-circuit leaves this test green. recordProgress with an unchanged
	// status, no kind and no title still refuses to write — deleting the
	// short-circuit made a probe log initial=2 returned=2 runRevision=2. So the
	// short-circuit is a short cut, not the only guard, and no assertion here
	// can separate the two. A caller that ever passes a kind or a title would
	// need the short-circuit, and that caller does not exist.
}

// A real drag writes the status it was dropped into, and the status has to be
// one the target column can hold: "running" dropped into finished, or a gate
// kind into a status column, are caller mistakes rather than writes.
func TestBoardChangeStatusWritesOnlyAStatusTheTargetColumnHolds(t *testing.T) {
	store, data, taskID := boardFixture(t, "queued")
	updated, err := store.BoardChangeStatus(taskID, ColumnQueued, ColumnRunning, "running", nil, data.Revision, 3)
	if err != nil {
		t.Fatalf("queued -> running: %v", err)
	}
	if updated.Runs[0].Status != "running" {
		t.Fatalf("the run must take the dropped status: %q", updated.Runs[0].Status)
	}
	if BoardColumnOf(&updated, &updated.Tasks[0]) != ColumnRunning {
		t.Fatalf("the card must now derive the running column")
	}

	load := func() Data {
		d, err := (Store{Path: store.Path}).Load()
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	// Each bad case starts from the column the card is actually in, so the only
	// thing wrong with it is the status/column pairing.
	for _, bad := range []struct {
		name   string
		status string
		kind   *string
		to     BoardColumn
		from   BoardColumn
	}{
		{"running into finished", "running", nil, ColumnFinished, ColumnRunning},
		// Attention accepts "ready" only with a result_review kind; without one it
		// is a status the target column cannot hold.
		{"ready without a review kind into attention", "ready", nil, ColumnAttention, ColumnRunning},
		// Finished holds ready/cancelled only: a queued status dropped there is a
		// pairing the column rejects on its own.
		{"queued into finished", "queued", nil, ColumnFinished, ColumnRunning},
	} {
		current := load()
		expectedRevision := current.Revision
		if _, err := store.BoardChangeStatus(taskID, bad.from, bad.to, bad.status, bad.kind, expectedRevision, 4); taskCode(err) != "invalid_input" {
			t.Fatalf("%s: got %v, want invalid_input", bad.name, err)
		}
		if after := load(); after.Revision != expectedRevision {
			t.Fatalf("%s: a refused drop wrote a revision: %d -> %d", bad.name, expectedRevision, after.Revision)
		}
	}
}

// The drag commands share one refusal ladder with the project drop: stale
// revision, a source column that no longer matches, and an archived task each
// have their own code because the interface's recovery differs.
func TestBoardChangeStatusRefusalsAreDistinct(t *testing.T) {
	store, data, taskID := boardFixture(t, "queued")
	before := readDocument(t, store.Path)
	if _, err := store.BoardChangeStatus(taskID, ColumnQueued, ColumnRunning, "running", nil, data.Revision-1, 3); taskCode(err) != "stale_revision" {
		t.Fatalf("stale revision: got %v, want stale_revision", err)
	}
	if _, err := store.BoardChangeStatus(taskID, ColumnFinished, ColumnRunning, "running", nil, data.Revision, 3); taskCode(err) != "source_column_mismatch" {
		t.Fatalf("a source column that moved: got %v, want source_column_mismatch", err)
	}
	archived, err := store.Archive(taskID, true, data.Revision, 4)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BoardChangeStatus(taskID, ColumnQueued, ColumnRunning, "running", nil, archived.Revision, 5); taskCode(err) != "task_archived" {
		t.Fatalf("an archived task: got %v, want task_archived", err)
	}
	if _, err := store.BoardChangeStatus("00000000-0000-0000-0000-000000000000", ColumnQueued, ColumnRunning, "running", nil, archived.Revision, 5); taskCode(err) != "not_found" {
		t.Fatalf("an unknown task: got %v, want not_found", err)
	}
	if after := readDocument(t, store.Path); after == before {
		t.Fatal("the archive above is a real write; check the fixture")
	}
	// The drag refusals themselves wrote nothing: the document still holds the
	// archived task and one run, and its revision is the one the archive made.
	current, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	if current.Revision != archived.Revision {
		t.Fatalf("a refused drag wrote a revision: %d want %d", current.Revision, archived.Revision)
	}
}

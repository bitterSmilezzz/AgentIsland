package tasks

import (
	"errors"
	"path/filepath"
	"testing"
)

// Archive is the only write path in this package with no test of its own:
// ui.go's task_archive command reaches it, but every board test only asserted
// that an archived task cannot be dragged. The write itself — recording the
// timestamp, clearing it on restore, and refusing a stale revision — was never
// driven, and nothing checked that the change reached the file rather than only
// the returned value.

func TestArchiveWritesAndRestoresTheTimestamp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.v1.json")
	store := WriteStore{Path: path}
	reader := Store{Path: path}
	created, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	task := created.Tasks[0]

	archived, err := store.Archive(task.ID, true, created.Revision, 10)
	if err != nil {
		t.Fatal(err)
	}

	assertStored := func(revision, taskRevision uint64, updated int64, archivedAt *int64) {
		t.Helper()
		data, err := reader.Load()
		if err != nil {
			t.Fatal(err)
		}
		if data.Revision != revision || len(data.Tasks) != 1 {
			t.Fatalf("stored revision = %d, want %d, tasks = %d, want 1", data.Revision, revision, len(data.Tasks))
		}
		got := data.Tasks[0]
		if got.ID != task.ID || got.Revision != taskRevision || got.UpdatedMS != updated {
			t.Fatalf("stored task has wrong identity, revision or update time: %+v", got)
		}
		if archivedAt == nil {
			if got.ArchivedMS != nil {
				t.Fatalf("restored task still archived at %d", *got.ArchivedMS)
			}
		} else if got.ArchivedMS == nil || *got.ArchivedMS != *archivedAt {
			t.Fatalf("stored task must be archived at %d: %+v", *archivedAt, got)
		}
	}
	assertStored(created.Revision+1, task.Revision+1, 10, int64Ptr(10))

	/* An archive is a write like any other: it publishes a new revision, so a
	 * caller holding the pre-archive revision is stale and must be refused
	 * rather than silently reverting the flag. */
	var taskErr Error
	if _, err := store.Archive(task.ID, false, created.Revision, 20); !errors.As(err, &taskErr) || taskErr.Code != "stale_revision" {
		t.Fatalf("restore with a stale revision: got %v, want stale_revision", err)
	}
	assertStored(archived.Revision, task.Revision+1, 10, int64Ptr(10))

	restored, err := store.Archive(task.ID, false, archived.Revision, 20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Archive("missing", true, restored.Revision, 30); !errors.As(err, &taskErr) || taskErr.Code != "not_found" {
		t.Fatalf("archive an unknown task: got %v, want not_found", err)
	}
	assertStored(archived.Revision+1, task.Revision+2, 20, nil)
}

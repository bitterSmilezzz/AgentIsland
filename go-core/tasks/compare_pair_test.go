package tasks

import (
	"errors"
	"path/filepath"
	"testing"
)

// compareFixture builds two identical versions of one artifact, which is the
// state the compare command runs in.
func compareFixture(t *testing.T) (WriteStore, Data, string, string, string) {
	t.Helper()
	store := WriteStore{Path: filepath.Join(t.TempDir(), "tasks.v1.json")}
	data, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	taskID, title := data.Tasks[0].ID, "方案"
	body := "第一版正文"
	data, err = store.RecordProgress(taskID, "ready", nil, &title, &body, data.Revision, 2)
	if err != nil {
		t.Fatal(err)
	}
	firstID := data.Artifacts[0].ID
	data, err = store.RecordArtifactVersion(taskID, firstID, title, "第二版正文", data.Revision, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Artifacts) != 2 {
		t.Fatalf("fixture needs two versions: %+v", data.Artifacts)
	}
	return store, data, taskID, firstID, data.Artifacts[1].ID
}

func taskCode(err error) string {
	var taskErr Error
	if errors.As(err, &taskErr) {
		return taskErr.Code
	}
	return ""
}

// Comparing is only meaningful inside one version chain: two artifacts of the
// same task can belong to different logical artifacts, and showing a diff
// between them would present two unrelated documents as one document's
// history. The desktop command reaches this refusal but nothing asserted it.
func TestComparePairRefusesVersionsFromDifferentChains(t *testing.T) {
	store, data, taskID, firstID, secondID := compareFixture(t)
	from, fromRef, to, toRef, err := data.LocalArtifactVersionPair(taskID, firstID, secondID, data.Revision)
	if err != nil {
		t.Fatalf("two versions of one artifact must compare: %v", err)
	}
	if from.Revision != 1 || to.Revision != 2 || fromRef == nil || toRef == nil {
		t.Fatalf("the pair must carry both revisions and both bodies: %+v %+v", from, to)
	}

	// A second chain on the same task: same owner, different logical artifact.
	body := "另一条链"
	data, err = store.RecordProgress(taskID, "ready", nil, ptr("另案"), &body, data.Revision, 4)
	if err != nil {
		t.Fatalf("a second chain: %v", err)
	}
	if len(data.Artifacts) != 3 {
		t.Fatalf("fixture needs a third artifact: %+v", data.Artifacts)
	}
	otherID := data.Artifacts[2].ID
	_, _, _, _, err = data.LocalArtifactVersionPair(taskID, firstID, otherID, data.Revision)
	if taskCode(err) != "source_mismatch" {
		t.Fatalf("comparing across chains: got %v, want source_mismatch", err)
	}
}

// The revision guard belongs to the pair lookup, not to the caller: a stale
// document must be refused before either version is resolved.
func TestComparePairRefusesAStaleDocumentFirst(t *testing.T) {
	_, data, taskID, firstID, secondID := compareFixture(t)
	for _, call := range []struct {
		name string
		from string
		to   string
	}{
		{"valid pair", firstID, secondID},
		{"unknown artifact", firstID, "00000000-0000-0000-0000-000000000000"},
	} {
		_, _, _, _, err := data.LocalArtifactVersionPair(taskID, call.from, call.to, data.Revision-1)
		if taskCode(err) != "conflict" {
			t.Fatalf("%s with a stale revision: got %v, want conflict", call.name, err)
		}
	}
}

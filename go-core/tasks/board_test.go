package tasks

import (
	"errors"
	"path/filepath"
	"testing"
)

func textPtr(value string) *string { return &value }

// The board column is derived from the run state, not stored. These cases pin
// the four columns and the attention override; removing any of the branches in
// BoardColumnOf kept the whole package green before.
func TestBoardColumnOfDerivesTheColumnFromRunState(t *testing.T) {
	data := Data{Runs: []Run{
		{ID: "run-one", TaskID: "t", Status: "running"},
		{ID: "run-two", TaskID: "t", Status: "queued"},
		{ID: "run-three", TaskID: "t", Status: "ready"},
		{ID: "run-four", TaskID: "t", Status: "waiting"},
		{ID: "run-five", TaskID: "t", Status: "failed"},
		{ID: "run-six", TaskID: "t", Status: "running"},
	}}
	cases := []struct {
		name string
		run  *string
		want BoardColumn
	}{
		{"no run is queued", nil, ColumnQueued},
		{"running", textPtr("run-one"), ColumnRunning},
		{"queued", textPtr("run-two"), ColumnQueued},
		{"ready is finished", textPtr("run-three"), ColumnFinished},
		{"waiting asks for attention", textPtr("run-four"), ColumnAttention},
		{"failed asks for attention", textPtr("run-five"), ColumnAttention},
		{"a run id that is not in the store is queued", textPtr("run-missing"), ColumnQueued},
	}
	for _, tc := range cases {
		task := Task{ID: "t", CurrentRunID: tc.run}
		if got := BoardColumnOf(&data, &task); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}

	// An open attention on the current run outranks a healthy "running" status.
	withAttention := Data{Runs: data.Runs, Attentions: []Attention{{ID: "a", RunID: "run-six", State: "open"}}}
	attended := Task{ID: "t", CurrentRunID: textPtr("run-six")}
	if got := BoardColumnOf(&withAttention, &attended); got != ColumnAttention {
		t.Errorf("an open attention must win over running: %q", got)
	}
	// A resolved attention must not keep the task in the attention column.
	resolved := Data{Runs: data.Runs, Attentions: []Attention{{ID: "a", RunID: "run-six", State: "resolved"}}}
	if got := BoardColumnOf(&resolved, &attended); got != ColumnRunning {
		t.Errorf("a resolved attention must not hold the attention column: %q", got)
	}
}

// statusMatchesColumn is the guard that stops a drag from recording a local
// status the target column cannot hold.
func TestStatusMatchesColumn(t *testing.T) {
	kind := func(value string) *string { return &value }
	cases := []struct {
		status string
		kind   *string
		target BoardColumn
		want   bool
	}{
		{"failed", nil, ColumnAttention, true},
		{"waiting", kind("answer"), ColumnAttention, true},
		{"waiting", kind("plan_approval"), ColumnAttention, true},
		{"waiting", kind("confirmation"), ColumnAttention, true},
		{"waiting", kind("result_review"), ColumnAttention, false},
		{"ready", kind("result_review"), ColumnAttention, true},
		{"running", nil, ColumnRunning, true},
		{"running", kind("answer"), ColumnRunning, false},
		{"queued", nil, ColumnQueued, true},
		{"ready", nil, ColumnFinished, true},
		{"cancelled", nil, ColumnFinished, true},
		{"ready", kind("answer"), ColumnFinished, false},
		{"anything", nil, ColumnProjectGroup, false},
	}
	for _, tc := range cases {
		if got := statusMatchesColumn(tc.status, tc.kind, tc.target); got != tc.want {
			t.Errorf("statusMatchesColumn(%q, %v, %q) = %v, want %v", tc.status, tc.kind, tc.target, got, tc.want)
		}
	}
}
// A drop on the project group is a change of ownership. The Rust original
// returned DragAction::ChangeOwnership here; the Go port returned a no-op, so
// the write below was unreachable and a drop silently did nothing (BUG-052).
func TestBoardMoveProjectMovesTheTaskIntoTheGroup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	seed := Default()
	seed.Projects = []Project{{ID: "proj-one", Name: "Proj"}}
	seed.Tasks = []Task{{ID: "task-one", Title: "T"}}
	if err := (WriteStore{Path: path}).write(&seed); err != nil {
		t.Fatal(err)
	}
	store := WriteStore{Path: path}
	loaded, err := (Store{Path: path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	projectID := "proj-one"
	data, err := store.BoardMoveProject("task-one", ColumnQueued, &projectID, loaded.Revision, 42)
	if err != nil {
		t.Fatalf("moving into the group must succeed, got %v", err)
	}
	for _, task := range data.Tasks {
		if task.ID != "task-one" {
			continue
		}
		if task.ProjectID == nil || *task.ProjectID != projectID {
			t.Fatalf("the task did not move into the project group: %+v", task)
		}
		if task.Revision == 0 {
			t.Fatal("a real move must bump the task revision")
		}
		return
	}
	t.Fatalf("the task disappeared")
}

// The same drop, but the task is already in that project: nothing is written,
// so the aggregate revision must not move either.
func TestBoardMoveProjectIsANoopWhenAlreadyInThatProject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	project := "proj-one"
	seed := Default()
	seed.Projects = []Project{{ID: project, Name: "Proj"}}
	seed.Tasks = []Task{{ID: "task-one", Title: "T", ProjectID: &project}}
	if err := (WriteStore{Path: path}).write(&seed); err != nil {
		t.Fatal(err)
	}
	store := WriteStore{Path: path}
	loaded, err := (Store{Path: path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	data, err := store.BoardMoveProject("task-one", ColumnQueued, &project, loaded.Revision, 42)
	if err != nil {
		t.Fatalf("a same-project drop must be a no-op, got %v", err)
	}
	if data.Revision != loaded.Revision {
		t.Fatalf("a no-op must not bump the aggregate revision: %d -> %d", loaded.Revision, data.Revision)
	}
}

// A drop towards a project that does not exist is refused by name.
func TestBoardMoveProjectRefusesAMissingProject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	seed := Default()
	seed.Tasks = []Task{{ID: "task-one", Title: "T"}}
	if err := (WriteStore{Path: path}).write(&seed); err != nil {
		t.Fatal(err)
	}
	store := WriteStore{Path: path}
	loaded, err := (Store{Path: path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	missing := "proj-absent"
	_, err = store.BoardMoveProject("task-one", ColumnQueued, &missing, loaded.Revision, 42)
	if err == nil {
		t.Fatal("a drop onto a missing project must be refused")
	}
	// The refusal must name the reason: "target_not_found", not a generic
	// "ownership change" that the caller would treat as a success.
	var refusal Error
	if !errors.As(err, &refusal) || refusal.Code != "target_not_found" {
		t.Fatalf("expected target_not_found, got %v", err)
	}
	// And nothing may have been written: the stored task keeps its project.
	stored, err := (Store{Path: path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range stored.Tasks {
		if task.ID == "task-one" && task.ProjectID != nil {
			t.Fatalf("a refused drop must not change ownership: %+v", task)
		}
	}
}

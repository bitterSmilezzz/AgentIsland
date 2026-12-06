package tasks

import (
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

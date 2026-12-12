package tasks

import "testing"

// SUP-02: what the pending overview orders by, and what it deliberately does not
// correct.
//
// The order is priority first, then the wall clock the last write recorded. This
// case pins the second half so a later "improvement" cannot silently change what
// the list means: a clock that jumps (sleep) or is set back (the user) makes
// UpdatedMS disagree with real chronology, and this package sorts the value it
// was given rather than inventing a sequence it cannot prove. Introducing one is
// a decision (docs/spec/待决项对照.md, SUP-02), not a change to make here.

func attentionFixture() Data {
	return Data{
		Tasks: []Task{
			{ID: "older", Title: "older", CurrentRunID: strPtrLocal("run-a"), UpdatedMS: 1000},
			{ID: "newer", Title: "newer", CurrentRunID: strPtrLocal("run-b"), UpdatedMS: 2000},
		},
		Runs: []Run{
			{ID: "run-a", TaskID: "older", Status: "waiting"},
			{ID: "run-b", TaskID: "newer", Status: "waiting"},
		},
	}
}

func strPtrLocal(value string) *string { return &value }

func TestSummarizeOrdersByTheRecordedClockNewestFirst(t *testing.T) {
	summary := Summarize(attentionFixture())
	if summary.Total != 2 || summary.First == nil {
		t.Fatalf("summary = %+v, want both tasks and a first entry", summary)
	}
	if summary.First.TaskID != "newer" {
		t.Fatalf("first = %q, want the later timestamp first", summary.First.TaskID)
	}
}

func TestSummarizeDoesNotCorrectAClockThatWentBackwards(t *testing.T) {
	// A task updated after a clock rewind carries a smaller stamp than one updated
	// before it. The order follows the stamps, so the list puts the actually-newer
	// task last. That is the honest state of the data: the alternative would be for
	// this package to invent an order, and it has no monotonic source to invent one
	// from.
	data := attentionFixture()
	data.Tasks[0].UpdatedMS = 3000 // "older" was touched after the clock rewound
	if summary := Summarize(data); summary.First == nil || summary.First.TaskID != "older" {
		t.Fatalf("first = %+v, want the larger recorded stamp first even after a rewind", summary.First)
	}
}

func TestSummarizePutsPriorityBeforeRecency(t *testing.T) {
	// The list is "what needs attention", not "what changed last": a higher-priority
	// item must outrank a lower-priority one even when the latter has a newer stamp.
	// A waiting gate (priority 4 from kindInfo's default) versus a plan approval
	// (priority 1) makes the two levels distinguishable.
	data := Data{
		Tasks: []Task{
			{ID: "plain", Title: "plain", CurrentRunID: strPtrLocal("run-p"), UpdatedMS: 9000},
			{ID: "approval", Title: "approval", CurrentRunID: strPtrLocal("run-a"), UpdatedMS: 1000},
		},
		Runs: []Run{
			{ID: "run-p", TaskID: "plain", Status: "waiting"},
			{ID: "run-a", TaskID: "approval", Status: "waiting"},
		},
		Attentions: []Attention{
			{ID: "gate-a", RunID: "run-a", Kind: "plan_approval", State: "open"},
		},
	}
	if summary := Summarize(data); summary.First == nil || summary.First.TaskID != "approval" {
		t.Fatalf("first = %+v, want the higher-priority approval despite the older stamp", summary.First)
	}
}

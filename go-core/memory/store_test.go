package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRememberAndRecallRoundTrip pins the basic loop: a note written under one
// topic comes back when that topic is asked for.
func TestRememberAndRecallRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if _, _, err := store.Remember("task-a", "the deploy target is staging", 1000); err != nil {
		t.Fatal(err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	got := Recall(document, []string{"task-a"}, 0)
	if len(got) != 1 || got[0].Text != "the deploy target is staging" {
		t.Fatalf("recall: %+v", got)
	}
}

// TestTopicsAreIsolated is the whole point of topics: a note filed for one line
// of work must not appear in another that shares the process.
func TestTopicsAreIsolated(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	for _, pair := range []struct{ topic, text string }{
		{"task-a", "a-only note"},
		{"task-b", "b-only note"},
	} {
		if _, _, err := store.Remember(pair.topic, pair.text, 1000); err != nil {
			t.Fatal(err)
		}
	}
	document, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	got := Recall(document, []string{"task-a"}, 0)
	if len(got) != 1 || strings.Contains(got[0].Text, "b-only") {
		t.Fatalf("task-a saw another topic: %+v", got)
	}
	if topics := Topics(document); len(topics) != 2 {
		t.Fatalf("topics: %+v", topics)
	}
}

// TestRecallWithNoTopicsReturnsNothing keeps a caller that forgot to declare
// its topics from being handed the whole store.
func TestRecallWithNoTopicsReturnsNothing(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if _, _, err := store.Remember("task-a", "secret", 1000); err != nil {
		t.Fatal(err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	// An empty list is the shape a caller produces when it declares nothing,
	// and the store does hold a note: the guard is what keeps that note from
	// being handed out.
	for _, declared := range [][]string{nil, {}} {
		if got := Recall(document, declared, 0); len(got) != 0 {
			t.Fatalf("an undeclared topic list %v recalled a note: %+v", declared, got)
		}
	}
}

// TestRecallOrdersNewestFirstAndHonorsLimit pins the order a caller relies on
// when only a few notes fit in a prompt.
func TestRecallOrdersNewestFirstAndHonorsLimit(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	for i, text := range []string{"oldest", "middle", "newest"} {
		if _, _, err := store.Remember("task-a", text, int64(1000+i)); err != nil {
			t.Fatal(err)
		}
	}
	document, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	got := Recall(document, []string{"task-a"}, 2)
	if len(got) != 2 || got[0].Text != "newest" || got[1].Text != "middle" {
		t.Fatalf("order or limit: %+v", got)
	}
}

// TestRememberIsIdempotent pins the retry case: the same note written twice in
// the same millisecond is one entry, so a caller recovering from a timeout does
// not accumulate duplicates.
func TestRememberIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	for i := 0; i < 2; i++ {
		if _, _, err := store.Remember("task-a", "same note", 1000); err != nil {
			t.Fatal(err)
		}
	}
	document, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(document.Entries) != 1 {
		t.Fatalf("duplicate entries: %+v", document.Entries)
	}
}

// TestRefusalsAreStableCodes pins each refusal so a caller learns the rule from
// the answer rather than from a guess.
func TestRefusalsAreStableCodes(t *testing.T) {
	store := New(t.TempDir())
	cases := []struct {
		topic, text string
		want        error
	}{
		{"", "note", ErrNoTopic},
		{"  ", "note", ErrNoTopic},
		{"task-a", "", ErrEmptyText},
		{"task-a", "   ", ErrEmptyText},
		{"task-a", strings.Repeat("x", MaxEntryBytes+1), ErrTooLong},
	}
	for _, c := range cases {
		if _, _, err := store.Remember(c.topic, c.text, 1); !errors.Is(err, c.want) {
			t.Fatalf("topic=%q len=%d: want %v, got %v", c.topic, len(c.text), c.want, err)
		}
	}
}

// TestCorruptAndFutureFilesAreRefusedUntouched pins the preservation rule: a
// file this reader cannot trust is reported, never rewritten or truncated.
func TestCorruptAndFutureFilesAreRefusedUntouched(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	for _, body := range []string{
		"{ not json",
		`{"version": 99, "entries": []}`,
		`{"version": 1, "entries": [], "unknown": true}`,
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := New(dir).Load()
		if err == nil {
			t.Fatalf("body %q must be refused", body)
		}
		after, readErr := os.ReadFile(path)
		if readErr != nil || string(after) != body {
			t.Fatalf("the refused file changed: %s", after)
		}
	}
}

// TestMissingFileIsAnEmptyStore pins the first-run case: no file is not an
// error, and reading it does not create one.
func TestMissingFileIsAnEmptyStore(t *testing.T) {
	dir := t.TempDir()
	document, err := New(dir).Load()
	if err != nil || len(document.Entries) != 0 {
		t.Fatalf("missing file: %+v %v", document, err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
		t.Fatalf("the read created a document: %v", err)
	}
}

// TestSaveIsAtomicAndBounded pins two properties the store needs: no staging
// file survives a save, and the entry count stays bounded.
func TestSaveIsAtomicAndBounded(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	for i := 0; i < MaxEntries+5; i++ {
		if _, _, err := store.Remember("task-a", fmt.Sprintf("note-%d", i), int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	temporary, err := filepath.Glob(filepath.Join(dir, "."+FileName+".*"))
	if err != nil || len(temporary) != 0 {
		t.Fatalf("staging files survived: %v %v", temporary, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	var document Document
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("the written document is not whole: %v", err)
	}
	if len(document.Entries) != MaxEntries {
		t.Fatalf("the store must stay bounded: %d", len(document.Entries))
	}
}

// TestForgetRemovesExactlyOneAndReportsAMiss pins the deletion contract.
func TestForgetRemovesExactlyOneAndReportsAMiss(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	document, entry, err := store.Remember("task-a", "note", 1000)
	if err != nil {
		t.Fatal(err)
	}
	document, err = Forget(document, entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(document); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget(document, entry.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("forgetting a missing id: %v", err)
	}
	fresh, err := store.Load()
	if err != nil || len(fresh.Entries) != 0 {
		t.Fatalf("forget did not persist: %+v %v", fresh, err)
	}
}

// TestSummaryNamesCountsWithoutLeakingText keeps the summary usable for a UI
// without printing any note.
func TestSummaryNamesCountsWithoutLeakingText(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if _, _, err := store.Remember("task-a", "very secret note", 1000); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Remember("task-b", "another note", 1000); err != nil {
		t.Fatal(err)
	}
	document, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	counts := Summary(document)
	if counts["task-a"] != 1 || counts["task-b"] != 1 {
		t.Fatalf("summary: %+v", counts)
	}
	if _, ok := counts["very secret note"]; ok {
		t.Fatal("the summary leaked note text")
	}
}

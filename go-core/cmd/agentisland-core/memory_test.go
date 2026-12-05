package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/memory"
)

// TestMemoryRememberThenRecallIsTopicScoped pins the whole CLI loop: a note
// written for one topic comes back for that topic and not for another.
func TestMemoryRememberThenRecallIsTopicScoped(t *testing.T) {
	dir := t.TempDir()
	writeNote(t, dir, "task-a", "deploy target is staging")
	writeNote(t, dir, "task-b", "someone else's note")
	out, code, err := captureStdout(func() int {
		return run([]string{"memory", "recall", "--dir", dir, "--topics", "task-a"})
	})
	if err != nil || code != 0 {
		t.Fatalf("recall: code=%d err=%v", code, err)
	}
	if !strings.Contains(out, "deploy target is staging") {
		t.Fatalf("the note is missing: %s", out)
	}
	if strings.Contains(out, "someone else's note") {
		t.Fatalf("another topic leaked into the answer: %s", out)
	}
}

// TestMemoryRecallWithoutTopicsReturnsNothing pins the safety rule at the CLI
// too: a caller that declares no topics is handed no notes.
func TestMemoryRecallWithoutTopicsReturnsNothing(t *testing.T) {
	dir := t.TempDir()
	writeNote(t, dir, "task-a", "a note")
	out, code, err := captureStdout(func() int {
		return run([]string{"memory", "recall", "--dir", dir})
	})
	if err != nil || code != 0 {
		t.Fatalf("recall: code=%d err=%v", code, err)
	}
	if strings.Contains(out, "a note") {
		t.Fatalf("an undeclared topic list recalled a note: %s", out)
	}
}

// TestMemoryTopicsShowsCountsAndNoText pins the summary surface: it is usable
// for a list view without printing what was remembered.
func TestMemoryTopicsShowsCountsAndNoText(t *testing.T) {
	dir := t.TempDir()
	writeNote(t, dir, "task-a", "secret text one")
	writeNote(t, dir, "task-a", "secret text two")
	out, code, err := captureStdout(func() int {
		return run([]string{"memory", "topics", "--dir", dir})
	})
	if err != nil || code != 0 {
		t.Fatalf("topics: code=%d err=%v", code, err)
	}
	var answer struct {
		Topics []string       `json:"topics"`
		Counts map[string]int `json:"counts"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if len(answer.Topics) != 1 || answer.Counts["task-a"] != 2 {
		t.Fatalf("summary: %s", out)
	}
	for _, text := range []string{"secret text one", "secret text two"} {
		if strings.Contains(out, text) {
			t.Fatalf("the summary leaked note text: %s", out)
		}
	}
}

// TestMemoryForgetRemovesTheNote pins the deletion loop end to end.
func TestMemoryForgetRemovesTheNote(t *testing.T) {
	dir := t.TempDir()
	writeNote(t, dir, "task-a", "disposable note")
	document, err := memory.New(dir).Load()
	if err != nil || len(document.Entries) != 1 {
		t.Fatalf("setup: %+v %v", document, err)
	}
	id := document.Entries[0].ID
	out, code, err := captureStdout(func() int {
		return run([]string{"memory", "forget", "--dir", dir, "--id", id})
	})
	if err != nil || code != 0 {
		t.Fatalf("forget: code=%d err=%v", code, err)
	}
	if !strings.Contains(out, id) {
		t.Fatalf("the answer must name what was removed: %s", out)
	}
	if again := runMemory([]string{"forget", "--dir", dir, "--id", id}); again != 1 {
		t.Fatalf("forgetting a missing id must fail, got %d", again)
	}
}

// TestMemoryRefusesOversizedNote keeps a document from being pasted into the
// store through the CLI.
func TestMemoryRefusesOversizedNote(t *testing.T) {
	dir := t.TempDir()
	saved := os.Stdin
	// Use a file rather than an os.Pipe: writing MaxEntryBytes+1 bytes into a
	// pipe nobody drains blocks the writer before the code under test runs. On
	// Windows the pipe buffer is about 4 KiB, so the test hung for 10 minutes
	// instead of reaching the assertion. A regular file cannot block.
	notePath := filepath.Join(dir, "oversized-note.txt")
	if err := os.WriteFile(notePath, []byte(strings.Repeat("x", memory.MaxEntryBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(notePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	os.Stdin = file
	defer func() { os.Stdin = saved }()
	if code := runMemory([]string{"remember", "--dir", dir, "--topic", "task-a"}); code != 2 {
		t.Fatalf("an oversized note must be refused as misuse, got %d", code)
	}
}

// TestMemoryBadUsageIsMisuse keeps a wrong command line apart from a read
// failure.
func TestMemoryBadUsageIsMisuse(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{},
		{"remember"},
		{"remember", "--dir", dir},
		{"recall", "--dir", dir, "--limit", "-1"},
		{"forget", "--dir", dir},
		{"topics"},
		{"forget", "--dir", dir, "--id", "x", "extra"},
		{"vault", "--dir", dir},
	} {
		if code := runMemory(args); code != 2 {
			t.Fatalf("%v must be misuse (2), got %d", args, code)
		}
	}
}

// TestMemoryReadDoesNotCreateTheDirectory pins the read-only rule: inspecting a
// missing memory directory must not create it.
func TestMemoryReadDoesNotCreateTheDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	if code := runMemory([]string{"topics", "--dir", dir}); code != 0 {
		t.Fatalf("a missing store is empty, not an error: %d", code)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the read created a directory: %v", err)
	}
}

func writeNote(t *testing.T, dir, topic, text string) {
	t.Helper()
	saved := os.Stdin
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = writer.WriteString(text)
		writer.Close()
	}()
	os.Stdin = reader
	code := runMemory([]string{"remember", "--dir", dir, "--topic", topic})
	os.Stdin = saved
	if code != 0 {
		t.Fatalf("remember %q: %d", text, code)
	}
}

// TestMemoryRecallHonorsTheTokenBudget pins the CLI surface: a budget trims the
// answer and reports what was dropped, so a caller can tell "everything fits"
// from "the query was too broad".
//
// The two notes are written through the store with explicit timestamps rather
// than through writeNote twice. Two writeNote calls record time.Now() to the
// millisecond, and when they land in the same millisecond Recall has to fall
// back to ID order — so which note is "newest" becomes a coin flip that decides
// whether the 4-token note or the 3-token note is kept. That made this case
// flake in CI on memory_test.go:200 (BUG-043); the recency the case means to
// test is now stated instead of sampled.
func TestMemoryRecallHonorsTheTokenBudget(t *testing.T) {
	dir := t.TempDir()
	store := memory.Store{Dir: dir}
	base := int64(1796258016000)
	if _, _, err := store.Remember("task-a", "one two three", base); err != nil {
		t.Fatalf("remember the older note: %v", err)
	}
	if _, _, err := store.Remember("task-a", "four five six seven", base+1); err != nil {
		t.Fatalf("remember the newer note: %v", err)
	}
	out, code, err := captureStdout(func() int {
		return run([]string{"memory", "recall", "--dir", dir, "--topics", "task-a", "--budget", "4"})
	})
	if err != nil || code != 0 {
		t.Fatalf("recall: code=%d err=%v", code, err)
	}
	var answer struct {
		Selected   int  `json:"selected"`
		Dropped    int  `json:"dropped"`
		Estimated  int  `json:"estimated_tokens"`
		OverBudget bool `json:"over_budget"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Selected != 1 || answer.Dropped != 1 || answer.Estimated != 4 {
		t.Fatalf("budget accounting: %s", out)
	}
	if answer.OverBudget {
		t.Fatalf("nothing exceeded the budget here: %s", out)
	}
}

// TestMemoryRecallWithoutBudgetReportsNoEstimate pins that an absent budget is
// not the same as a zero-token budget: nothing is dropped and nothing is claimed
// about the size.
func TestMemoryRecallWithoutBudgetReportsNoEstimate(t *testing.T) {
	dir := t.TempDir()
	writeNote(t, dir, "task-a", "one two three")
	out, code, err := captureStdout(func() int {
		return run([]string{"memory", "recall", "--dir", dir, "--topics", "task-a"})
	})
	if err != nil || code != 0 {
		t.Fatalf("recall: code=%d err=%v", code, err)
	}
	var answer struct {
		Selected  int `json:"selected"`
		Dropped   int `json:"dropped"`
		Estimated int `json:"estimated_tokens"`
	}
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Selected != 1 || answer.Dropped != 0 || answer.Estimated != 0 {
		t.Fatalf("no budget must not estimate: %s", out)
	}
}

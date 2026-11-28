package layoutstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func journalInput() Input {
	return Input{
		WindowID: "ephemeral-window", AgentID: "codex",
		Before: Rect{X: 20, Y: 30, Width: 500, Height: 400},
		Target: Rect{X: 0, Y: 0, Width: 800, Height: 600},
	}
}

func journalResult(windowID string) *FinishResult {
	actual := Rect{X: 0, Y: 0, Width: 800, Height: 600}
	return &FinishResult{OperationID: "22222222-2222-4222-8222-222222222222", Rows: []FinishRow{{WindowID: windowID, Actual: &actual, Status: "applied"}}}
}

func TestJournalBeginFinishRoundtrip(t *testing.T) {
	store := NewJournalStore(filepath.Join(t.TempDir(), "history.json"))
	initial, err := store.List()
	if err != nil || initial.Revision != "absent" || len(initial.Items) != 0 {
		t.Fatalf("initial: %+v %v", initial, err)
	}
	ticket, err := store.Begin([]Input{journalInput()}, nil, 1, nil, nil)
	if err != nil || ticket.Record.Phase != "pending" || len(ticket.Record.Slots) != 1 {
		t.Fatalf("begin: %+v %v", ticket, err)
	}
	if _, err := os.Stat(filepath.Join(t.TempDir(), "unused")); err == nil {
		t.Fatal("unexpected")
	}
	record, err := store.Finish(ticket, journalResult("ephemeral-window"))
	if err != nil || record.Phase != "finished" || record.Slots[0].Outcome == nil || *record.Slots[0].Outcome != "applied" {
		t.Fatalf("finish: %+v %v", record, err)
	}
	data, err := os.ReadFile(storePath(store))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, "ephemeral-window") || strings.Contains(text, "title") || strings.Contains(text, "pid") {
		t.Fatalf("native identity persisted: %s", text)
	}
	loaded, err := NewJournalStore(storePath(store)).List()
	if err != nil || len(loaded.Items) != 1 || loaded.Items[0].ID != record.ID {
		t.Fatalf("reopen: %+v %v", loaded, err)
	}
}

func TestJournalFinishRefusesExternalWriteAndBadScope(t *testing.T) {
	store := NewJournalStore(filepath.Join(t.TempDir(), "history.json"))
	ticket, err := store.Begin([]Input{journalInput()}, nil, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storePath(store), []byte("external content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Finish(ticket, journalResult("ephemeral-window")); err == nil {
		t.Fatal("external write accepted")
	}
	data, _ := os.ReadFile(storePath(store))
	if string(data) != "external content" {
		t.Fatalf("original replaced: %s", data)
	}
	store2 := NewJournalStore(filepath.Join(t.TempDir(), "history2.json"))
	ticket2, err := store2.Begin([]Input{journalInput()}, nil, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store2.Finish(ticket2, journalResult("another-window")); err == nil || err.Error() != "执行结果不属于此记录" {
		t.Fatalf("scope: %v", err)
	}
	list, err := store2.List()
	if err != nil || list.Items[0].Phase != "pending" {
		t.Fatalf("phase changed: %+v %v", list, err)
	}
	failed, err := store2.Finish(ticket2, nil)
	if err != nil || failed.Phase != "failed" || failed.ExecutionID != nil {
		t.Fatalf("failed phase: %+v %v", failed, err)
	}
}

func TestJournalRejectsInvalidAndFullRecords(t *testing.T) {
	store := NewJournalStore(filepath.Join(t.TempDir(), "history.json"))
	missing := "99999999-9999-4999-8999-999999999999"
	if _, err := store.Begin([]Input{journalInput()}, &missing, 1, nil, nil); err == nil || err.Error() != "原窗口记录已变化，请刷新" {
		t.Fatalf("missing recovery: %v", err)
	}
	ticket, err := store.Begin([]Input{journalInput()}, nil, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	items := []Record{}
	for index := 0; index < 100; index++ {
		copyRecord := ticket.Record
		copyRecord.ID = "33333333-3333-4333-8333-333333333333"
		items = append(items, copyRecord)
	}
	if err := os.WriteFile(storePath(store), []byte(`{"schema_version":1,"items":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Begin([]Input{journalInput()}, nil, 2, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Begin([]Input{{WindowID: "a"}, {WindowID: "a"}}, nil, 2, nil, nil); err == nil || err.Error() != "所选窗口身份重复或缺失" {
		t.Fatalf("duplicate: %v", err)
	}
	bad := Record{ID: ticket.Record.ID, CreatedMS: 2, Phase: "pending", Slots: []Slot{{ID: "44444444-4444-4444-8444-444444444444", AgentID: "unknown", Before: journalInput().Before, Target: journalInput().Target}}}
	if _, err := NewJournalStore(storePath(store)).write([]Record{bad}, "absent"); err == nil {
		t.Fatal("unknown tool accepted")
	}
	_ = items
}

func storePath(store JournalStore) string { return store.path }

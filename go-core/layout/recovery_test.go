package layout

import (
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/layoutstore"
)

func TestRecoveryPreviewBindsHistoryAndRecordsParent(t *testing.T) {
	displays := []DisplayArea{{ScreenID: "screen", Rect: Rect{X: 0, Y: 24, Width: 1440, Height: 900}, Scale: 2}}
	historyPath := filepath.Join(t.TempDir(), "history.json")
	journal := layoutstore.NewJournalStore(historyPath)
	before := Rect{X: 40, Y: 40, Width: 600, Height: 400}
	ticket, err := journal.Begin([]layoutstore.Input{{WindowID: "w", AgentID: "codex", Before: toStoreRect(before), Target: toStoreRect(before)}}, nil, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	actual := toStoreRect(before)
	if _, err := journal.Finish(ticket, &layoutstore.FinishResult{OperationID: "22222222-2222-4222-8222-222222222222", Rows: []layoutstore.FinishRow{{WindowID: "w", Actual: &actual, Status: "applied"}}}); err != nil {
		t.Fatal(err)
	}
	history, err := journal.List()
	if err != nil || len(history.Items) != 1 {
		t.Fatalf("history: %+v %v", history, err)
	}
	record := history.Items[0]
	handle, _ := execItem("win-current")
	handle.state.candidate.AgentID = "codex"
	window := handle.state.candidate
	candidateRect := Rect{X: 300, Y: 200, Width: 500, Height: 300}
	window.Rect = candidateRect
	handle.state.candidate.Rect = candidateRect
	store := NewStore()
	now := time.UnixMilli(1000)
	if _, err := store.ReplaceWithHandles(displays, []WindowCandidate{window}, map[string]Handle{"win-current": handle}, nil, now); err != nil {
		t.Fatal(err)
	}
	preview, err := store.PreviewRecovery(&journal, record.ID, record.Slots[0].ID, "win-current", history.Revision, 1, 500, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := preview.Geometry.Placements[0].Target; got != before {
		t.Fatalf("target: %+v", got)
	}
	if !preview.Geometry.Applicable || preview.Geometry.ScreenID != "screen" {
		t.Fatalf("geometry: %+v", preview.Geometry)
	}
	result, err := store.Apply(preview.PreviewID, preview.Revision, displays, &journal, nil, nil, 600, time.UnixMilli(600))
	if err != nil || result.RecordID == nil {
		t.Fatalf("apply: %+v %v", result, err)
	}
	history, err = journal.List()
	if err != nil || len(history.Items) != 2 {
		t.Fatalf("history after recovery: %+v %v", history, err)
	}
	if history.Items[1].RecoveryOf == nil || *history.Items[1].RecoveryOf != record.ID {
		t.Fatalf("recovery parent: %+v", history.Items[1])
	}
}

func TestRecoveryPreviewRejectsWrongToolHistoryAndOffscreen(t *testing.T) {
	displays := []DisplayArea{{ScreenID: "screen", Rect: Rect{X: 0, Y: 24, Width: 1440, Height: 900}, Scale: 2}}
	journal := layoutstore.NewJournalStore(filepath.Join(t.TempDir(), "history.json"))
	before := Rect{X: 40, Y: 40, Width: 600, Height: 400}
	ticket, err := journal.Begin([]layoutstore.Input{{WindowID: "w", AgentID: "codex", Before: toStoreRect(before), Target: toStoreRect(before)}}, nil, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journal.Finish(ticket, nil); err != nil {
		t.Fatal(err)
	}
	history, _ := journal.List()
	record := history.Items[0]
	handle, _ := execItem("win-current")
	handle.state.candidate.AgentID = "claude"
	window := handle.state.candidate
	store := NewStore()
	now := time.UnixMilli(1000)
	store.ReplaceWithHandles(displays, []WindowCandidate{window}, map[string]Handle{"win-current": handle}, nil, now)
	if _, err := store.PreviewRecovery(&journal, record.ID, record.Slots[0].ID, "win-current", history.Revision, 1, 500, now); err == nil || err.Error() != "所选窗口与历史工具不一致" {
		t.Fatalf("tool: %v", err)
	}
	if _, err := store.PreviewRecovery(&journal, record.ID, record.Slots[0].ID, "win-current", "stale", 1, 500, now); err == nil || err.Error() != "历史已变化，请刷新后核对" {
		t.Fatalf("history: %v", err)
	}
	handle.state.candidate.AgentID = "codex"
	window = handle.state.candidate
	store.ReplaceWithHandles(displays, []WindowCandidate{window}, map[string]Handle{"win-current": handle}, nil, now)
	far := Rect{X: 2000, Y: 40, Width: 600, Height: 400}
	farTicket, err := journal.Begin([]layoutstore.Input{{WindowID: "w2", AgentID: "codex", Before: toStoreRect(far), Target: toStoreRect(far)}}, nil, 2, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journal.Finish(farTicket, nil); err != nil {
		t.Fatal(err)
	}
	history, _ = journal.List()
	if _, err := store.PreviewRecovery(&journal, history.Items[1].ID, history.Items[1].Slots[0].ID, "win-current", history.Revision, 2, 500, now); err == nil || err.Error() != "历史位置超出当前屏幕工作区，请连接原屏幕或重新排列" {
		t.Fatalf("offscreen: %v", err)
	}
}

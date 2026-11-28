package layout

import (
	"path/filepath"
	"testing"
	"time"

	"agentisland.local/core/layoutstore"
)

func applyFixture(t *testing.T) (*Store, []DisplayArea, fake, Selected) {
	t.Helper()
	displays := []DisplayArea{{ScreenID: "screen", Rect: Rect{X: 0, Y: 24, Width: 1440, Height: 900}, Scale: 2}}
	fakeHandle, item := execItem("a")
	window := fakeHandle.state.candidate
	window.AgentID = "codex"
	window.Rect = item.Placement.Before
	handles := map[string]Handle{"a": fakeHandle}
	store := NewStore()
	if _, err := store.ReplaceWithHandles(displays, []WindowCandidate{window}, handles, nil, time.UnixMilli(500)); err != nil {
		t.Fatal(err)
	}
	return store, displays, fakeHandle, item
}

func TestApplyConsumesPreviewOnce(t *testing.T) {
	store, displays, handle, _ := applyFixture(t)
	preview, err := store.Preview([]string{"a"}, "screen", Grid, 10, 1, 500, time.UnixMilli(500))
	if err != nil {
		t.Fatal(err)
	}
	dto, err := store.Apply(preview.PreviewID, 1, displays, nil, nil, nil, 600, time.UnixMilli(600))
	if err != nil || !dto.UndoAvailable || handle.state.writes == 0 {
		t.Fatalf("apply: %+v %v writes=%d", dto, err, handle.state.writes)
	}
	if _, err := store.Apply(preview.PreviewID, 1, displays, nil, nil, nil, 600, time.UnixMilli(600)); err == nil || err.Error() != "请先预览窗口布局" {
		t.Fatalf("replay: %v", err)
	}
}

func TestApplyRejectsExpiredPreviewAndScreenChange(t *testing.T) {
	store, displays, _, _ := applyFixture(t)
	preview, err := store.Preview([]string{"a"}, "screen", Grid, 10, 1, 500, time.UnixMilli(500))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(preview.PreviewID, 1, displays, nil, nil, nil, 15500, time.UnixMilli(600)); err == nil || err.Error() != "预览已过期，请重新预览" {
		t.Fatalf("expiry: %v", err)
	}
	preview, err = store.Preview([]string{"a"}, "screen", Grid, 10, 1, 500, time.UnixMilli(500))
	if err != nil {
		t.Fatal(err)
	}
	changed := []DisplayArea{{ScreenID: "screen", Rect: Rect{X: 0, Y: 24, Width: 1440, Height: 800}, Scale: 2}}
	if _, err := store.Apply(preview.PreviewID, 1, changed, nil, nil, nil, 600, time.UnixMilli(600)); err == nil || err.Error() != "屏幕工作区已变化，请重新预览" {
		t.Fatalf("screen: %v", err)
	}
}

func TestApplyRecordsJournalAndUndo(t *testing.T) {
	store, displays, handle, _ := applyFixture(t)
	preview, err := store.Preview([]string{"a"}, "screen", Grid, 10, 1, 500, time.UnixMilli(500))
	if err != nil {
		t.Fatal(err)
	}
	journal := layoutstore.NewJournalStore(filepath.Join(t.TempDir(), "history.json"))
	dto, err := store.Apply(preview.PreviewID, 1, displays, &journal, nil, nil, 600, time.UnixMilli(600))
	if err != nil || dto.RecordID == nil || dto.RecordWarning != nil {
		t.Fatalf("apply with journal: %+v %v", dto, err)
	}
	list, err := journal.List()
	if err != nil || len(list.Items) != 1 || list.Items[0].Phase != "finished" {
		t.Fatalf("journal: %+v %v", list, err)
	}
	restored, err := store.Undo(dto.OperationID, nil, displays)
	if err != nil || restored.Windows[0].Status != StatusRestored || handle.state.writes != 2 {
		t.Fatalf("undo: %+v %v writes=%d", restored, err, handle.state.writes)
	}
	if restored.UndoAvailable {
		t.Fatal("undo remained available")
	}
}

func TestUndoBlocksDisconnectedScreens(t *testing.T) {
	store, displays, _, _ := applyFixture(t)
	preview, err := store.Preview([]string{"a"}, "screen", Grid, 10, 1, 500, time.UnixMilli(500))
	if err != nil {
		t.Fatal(err)
	}
	dto, err := store.Apply(preview.PreviewID, 1, displays, nil, nil, nil, 600, time.UnixMilli(600))
	if err != nil {
		t.Fatal(err)
	}
	other := []DisplayArea{{ScreenID: "other", Rect: Rect{X: 1600, Y: 0, Width: 1440, Height: 900}, Scale: 2}}
	result, err := store.Undo(dto.OperationID, nil, other)
	if err != nil || len(result.Windows) != 1 || result.Windows[0].Status != StatusFailed || result.Windows[0].Reason == nil || *result.Windows[0].Reason != "原位置所在屏幕不可用，重新连接后可重试" || !result.UndoAvailable {
		t.Fatalf("disconnected: %+v %v", result, err)
	}
}

func TestUndoRequiresTheLatestOperation(t *testing.T) {
	store, displays, _, _ := applyFixture(t)
	preview, err := store.Preview([]string{"a"}, "screen", Grid, 10, 1, 500, time.UnixMilli(500))
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.Apply(preview.PreviewID, 1, displays, nil, nil, nil, 600, time.UnixMilli(600))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Undo("other", nil, displays); err == nil || err.Error() != "此操作已失效，仅可撤销最近一次排列" {
		t.Fatalf("stale operation: %v", err)
	}
	_ = id
}

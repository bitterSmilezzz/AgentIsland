package layout

import (
	"testing"
	"time"
)

func serviceFixture() ([]DisplayArea, []WindowCandidate) {
	rect := Rect{X: -1200, Y: 24, Width: 1200, Height: 800}
	displays := []DisplayArea{{ScreenID: "screen", Rect: rect, Scale: 2}}
	windows := make([]WindowCandidate, 0, 2)
	for index := 0; index < 2; index++ {
		windows = append(windows, WindowCandidate{
			WindowID: "id" + string(rune('0'+index)), AgentID: "tool", Application: "Tool", Title: "duplicate title",
			Rect: rect, Movable: true, Resizable: true,
		})
	}
	return displays, windows
}

func TestSnapshotIdsAndSelectionOrder(t *testing.T) {
	store := NewStore()
	displays, windows := serviceFixture()
	now := time.UnixMilli(1000)
	snapshot, err := store.Replace(displays, windows, nil, now)
	if err != nil || snapshot.Revision != 1 {
		t.Fatalf("replace: %+v %v", snapshot, err)
	}
	if snapshot.Windows[0].ScreenID == nil || *snapshot.Windows[0].ScreenID != "screen" {
		t.Fatalf("screen assignment: %+v", snapshot.Windows[0])
	}
	preview, err := store.Preview([]string{"id1", "id0"}, "screen", SideBySide, 10, snapshot.Revision, 500, now)
	if err != nil || preview.Geometry.Placements[0].WindowID != "id1" || preview.ExpiresMS != 15500 || preview.Revision != 1 {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	if preview.PreviewID == "" || len(preview.PreviewID) != 36 {
		t.Fatalf("preview id: %q", preview.PreviewID)
	}
	if _, err := store.Preview([]string{"invented"}, "screen", Grid, 0, snapshot.Revision, 500, now); err == nil || err.Error() != "所选窗口已失效，请重新读取" {
		t.Fatalf("invented id: %v", err)
	}
	if _, err := store.Preview([]string{"id0"}, "other", Grid, 0, snapshot.Revision, 500, now); err == nil || err.Error() != "目标屏幕已失效，请重新读取" {
		t.Fatalf("other screen: %v", err)
	}
}

func TestRefreshInvalidatesOldRevisionAndPreview(t *testing.T) {
	store := NewStore()
	displays, windows := serviceFixture()
	now := time.UnixMilli(1000)
	if _, err := store.Replace(displays, windows, nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Preview([]string{"id0"}, "screen", Grid, 0, 1, 10, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Replace(displays, windows, nil, now); err != nil {
		t.Fatal(err)
	}
	if store.preview != nil {
		t.Fatal("refresh kept a stale preview")
	}
	if _, err := store.Preview([]string{"id0"}, "screen", Grid, 0, 1, 10, now); err == nil || err.Error() != "窗口列表已变化或过期，请重新读取" {
		t.Fatalf("old revision: %v", err)
	}
}

func TestStaleSnapshotAndOverflowDoNotIssuePreviews(t *testing.T) {
	store := NewStore()
	displays, windows := serviceFixture()
	now := time.UnixMilli(1000)
	if _, err := store.Replace(displays, windows, nil, now); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Preview([]string{"id0"}, "screen", Grid, 0, 1, ^uint64(0), now); err == nil || err.Error() != "预览时间无效" {
		t.Fatalf("overflow: %v", err)
	}
	store.readAt = now.Add(-61 * time.Second)
	if _, err := store.Preview([]string{"id0"}, "screen", Grid, 0, 1, 10, now); err == nil || err.Error() != "窗口列表已变化或过期，请重新读取" {
		t.Fatalf("stale: %v", err)
	}
}

func TestDuplicateIdsAndIncompleteRulesNeverAutoselect(t *testing.T) {
	store := NewStore()
	displays, windows := serviceFixture()
	windows[1].WindowID = windows[0].WindowID
	if _, err := store.Replace(displays, windows, nil, time.UnixMilli(1)); err == nil || err.Error() != "窗口读取身份重复，请重新读取" {
		t.Fatalf("duplicate: %v", err)
	}
	displays, windows = serviceFixture()
	windows = windows[:1]
	windows[0].AgentID = "codex"
	now := time.UnixMilli(1)
	snapshot, err := store.Replace(displays, windows, []string{"部分窗口未读取"}, now)
	if err != nil {
		t.Fatal(err)
	}
	selection, reason, err := store.ResolveRule([]string{"codex"}, map[string]string{"codex": "Codex"}, nil, snapshot.Revision, now)
	if err != nil || len(selection) != 0 || reason == nil || *reason != "窗口读取不完整，请重新选择并核对" {
		t.Fatalf("incomplete: %v %v %v", selection, reason, err)
	}
	store.Replace(displays, windows, nil, now)
	if _, _, err := store.RuleSelection([]string{"invented"}, "screen", 2, now); err == nil || err.Error() != "所选窗口已失效" {
		t.Fatalf("invented: %v", err)
	}
	if _, _, err := store.RuleSelection([]string{"id0", "id0"}, "screen", 2, now); err == nil || err.Error() != "不能重复选择窗口" {
		t.Fatalf("duplicate selection: %v", err)
	}
	if _, _, err := store.RuleSelection([]string{"id0"}, "other", 2, now); err == nil || err.Error() != "请选择目标屏幕" {
		t.Fatalf("bad screen: %v", err)
	}
	selection, reason, err = store.ResolveRule([]string{"codex"}, map[string]string{"codex": "Codex"}, nil, 2, now)
	if err != nil || reason != nil || len(selection) != 1 || selection[0] != "id0" {
		t.Fatalf("resolve: %v %v %v", selection, reason, err)
	}
}

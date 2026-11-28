package layout

import (
	"errors"
	"math"
	"time"

	"agentisland.local/core/layoutstore"
)

type recoveryIntent struct {
	recordID string
	revision string
}

// PreviewRecovery binds a historical slot to a fresh window of the same tool.
func (s *Store) PreviewRecovery(journal *layoutstore.JournalStore, recordID, slotID, windowID, historyRevision string, expectedRevision uint64, nowMS uint64, now time.Time) (Preview, error) {
	s.preview = nil
	s.previewAt = time.Time{}
	s.recovery = nil
	if journal == nil {
		return Preview{}, errors.New("历史不可用")
	}
	history, err := journal.List()
	if err != nil {
		return Preview{}, err
	}
	if history.Revision != historyRevision {
		return Preview{}, errors.New("历史已变化，请刷新后核对")
	}
	var record *layoutstore.Record
	for index := range history.Items {
		if history.Items[index].ID == recordID {
			record = &history.Items[index]
			break
		}
	}
	if record == nil {
		return Preview{}, errors.New("历史记录已不存在")
	}
	var slot *layoutstore.Slot
	for index := range record.Slots {
		if record.Slots[index].ID == slotID {
			slot = &record.Slots[index]
			break
		}
	}
	if slot == nil {
		return Preview{}, errors.New("历史位置已不存在")
	}
	snapshot := s.snapshot
	if snapshot == nil {
		return Preview{}, errors.New("请先读取当前窗口")
	}
	if snapshot.Revision != expectedRevision || now.Sub(s.readAt) >= snapshotTTL {
		return Preview{}, errors.New("窗口列表已变化或过期，请重新读取")
	}
	var window *WindowCandidate
	for index := range snapshot.Windows {
		if snapshot.Windows[index].WindowID == windowID {
			window = &snapshot.Windows[index]
			break
		}
	}
	if window == nil {
		return Preview{}, errors.New("请重新选择当前窗口")
	}
	if window.AgentID != slot.AgentID {
		return Preview{}, errors.New("所选窗口与历史工具不一致")
	}
	before := fromStoreRect(slot.Before)
	var display *DisplayArea
	for index := range snapshot.Displays {
		area := snapshot.Displays[index]
		if area.Rect.Valid() && !math.IsNaN(area.Scale) && !math.IsInf(area.Scale, 0) && area.Scale > 0 &&
			before.X >= area.Rect.X && before.Y >= area.Rect.Y &&
			before.X+before.Width <= area.Rect.X+area.Rect.Width &&
			before.Y+before.Height <= area.Rect.Y+area.Rect.Height {
			display = &snapshot.Displays[index]
			break
		}
	}
	if display == nil {
		return Preview{}, errors.New("历史位置超出当前屏幕工作区，请连接原屏幕或重新排列")
	}
	restriction := Verify(*window, window.Rect, before)
	var restrictionText *string
	if restriction != nil {
		text := restriction.Error()
		restrictionText = &text
	}
	geometry := Geometry{
		ScreenID: display.ScreenID, Template: Grid, Gap: 0, Applicable: restriction == nil,
		Placements: []Placement{{WindowID: window.WindowID, Before: window.Rect, Target: before, Restriction: restrictionText}},
	}
	if nowMS > ^uint64(0)-previewTTL {
		return Preview{}, errors.New("预览时间无效")
	}
	id, err := randomUUID()
	if err != nil {
		return Preview{}, err
	}
	preview := Preview{PreviewID: id, Revision: snapshot.Revision, CreatedMS: nowMS, ExpiresMS: nowMS + previewTTL, Geometry: geometry}
	s.recovery = &recoveryIntent{recordID: record.ID, revision: history.Revision}
	s.preview = &preview
	s.previewAt = now
	return preview, nil
}

func fromStoreRect(rect layoutstore.Rect) Rect {
	return Rect{X: rect.X, Y: rect.Y, Width: rect.Width, Height: rect.Height}
}

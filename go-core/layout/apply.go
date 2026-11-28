package layout

import (
	"errors"
	"math"
	"time"

	"agentisland.local/core/layoutstore"
)

func toStoreRect(rect Rect) layoutstore.Rect {
	return layoutstore.Rect{X: rect.X, Y: rect.Y, Width: rect.Width, Height: rect.Height}
}

func toStoreRectPtr(rect *Rect) *layoutstore.Rect {
	if rect == nil {
		return nil
	}
	value := toStoreRect(*rect)
	return &value
}

const recordWarning = "窗口已执行，历史记录未完整结算；保留本次撤销入口，请核对窗口和待核对记录，不重复排列。"

// Apply consumes one preview, rechecks the screen, records intent in the journal,
// then performs the bounded plan. The preview can never be replayed.
func (s *Store) Apply(previewID string, expectedRevision uint64, displays []DisplayArea, journal *layoutstore.JournalStore, journalRevision *string, workspace *layoutstore.WorkspaceContext, nowMS uint64, now time.Time) (ResultDto, error) {
	if s.preview == nil {
		return ResultDto{}, errors.New("请先预览窗口布局")
	}
	p := s.preview
	if p.PreviewID != previewID || p.Revision != expectedRevision {
		return ResultDto{}, errors.New("预览已变化，请重新预览")
	}
	s.preview = nil
	s.previewAt = time.Time{}
	recovery := s.recovery
	s.recovery = nil
	if nowMS < p.CreatedMS || nowMS >= p.ExpiresMS {
		return ResultDto{}, errors.New("预览已过期，请重新预览")
	}
	snapshot := s.snapshot
	if snapshot == nil || snapshot.Revision != expectedRevision || !p.Geometry.Applicable {
		return ResultDto{}, errors.New("预览不可应用，请检查窗口限制")
	}
	var previous *DisplayArea
	for index := range snapshot.Displays {
		if snapshot.Displays[index].ScreenID == p.Geometry.ScreenID {
			previous = &snapshot.Displays[index]
			break
		}
	}
	if previous == nil {
		return ResultDto{}, errors.New("目标屏幕已失效")
	}
	var current *DisplayArea
	for index := range displays {
		if displays[index].ScreenID == p.Geometry.ScreenID {
			current = &displays[index]
			break
		}
	}
	if current == nil {
		return ResultDto{}, errors.New("屏幕已变化，请重新读取并预览")
	}
	if previous.Scale != current.Scale || previous.Rect != current.Rect {
		return ResultDto{}, errors.New("屏幕工作区已变化，请重新预览")
	}
	selected := make([]Selected, 0, len(p.Geometry.Placements))
	intents := make([]layoutstore.Input, 0, len(p.Geometry.Placements))
	for _, placement := range p.Geometry.Placements {
		handle, ok := s.handles[placement.WindowID]
		if !ok {
			return ResultDto{}, errors.New("窗口身份已失效，请重新读取")
		}
		selected = append(selected, Selected{Handle: handle, Placement: placement})
		found := false
		for _, window := range snapshot.Windows {
			if window.WindowID == placement.WindowID {
				intents = append(intents, layoutstore.Input{WindowID: placement.WindowID, AgentID: window.AgentID, Before: toStoreRect(placement.Before), Target: toStoreRect(placement.Target)})
				found = true
				break
			}
		}
		if !found {
			return ResultDto{}, errors.New("排列来源窗口已变化")
		}
	}
	var ticket *layoutstore.Ticket
	var recoveryOf *string
	expectedJournal := journalRevision
	if recovery != nil {
		if journal == nil {
			return ResultDto{}, errors.New("历史不可用")
		}
		list, err := journal.List()
		if err != nil {
			return ResultDto{}, err
		}
		if list.Revision != recovery.revision {
			return ResultDto{}, errors.New("历史已变化，请刷新后重新预览")
		}
		recoveryOf = &recovery.recordID
		expectedJournal = &recovery.revision
	}
	if journal != nil {
		if expectedJournal != nil {
			list, err := journal.List()
			if err != nil {
				return ResultDto{}, err
			}
			if list.Revision != *expectedJournal {
				return ResultDto{}, errors.New("历史已变化，请刷新后重新预览")
			}
		}
		if nowMS > math.MaxInt64 {
			return ResultDto{}, errors.New("记录时间无效")
		}
		value, err := journal.Begin(intents, recoveryOf, int64(nowMS), expectedJournal, workspace)
		if err != nil {
			return ResultDto{}, err
		}
		ticket = &value
	}
	obstacles := make([]Obstacle, 0, len(snapshot.Windows))
	for _, window := range snapshot.Windows {
		selectedWindow := false
		for _, placement := range p.Geometry.Placements {
			if placement.WindowID == window.WindowID {
				selectedWindow = true
				break
			}
		}
		if selectedWindow {
			continue
		}
		handle, ok := s.handles[window.WindowID]
		if !ok {
			continue
		}
		if domain, ok := handle.CollisionDomain(); ok {
			obstacles = append(obstacles, Obstacle{Domain: *domain, Bounds: window.Rect})
		}
	}
	result, operation, err := ApplyOnDisplays(selected, displays, obstacles)
	if err != nil {
		if journal != nil && ticket != nil {
			if _, finishErr := journal.Finish(*ticket, nil); finishErr != nil {
				return ResultDto{}, errors.New(err.Error() + "；意图记录未完成结算，请核对历史")
			}
		}
		return ResultDto{}, err
	}
	s.operation = &operation
	if journal != nil && ticket != nil {
		rows := make([]layoutstore.FinishRow, 0, len(result.Windows))
		for _, row := range result.Windows {
			rows = append(rows, layoutstore.FinishRow{WindowID: row.WindowID, Actual: toStoreRectPtr(row.ActualRect), Status: string(row.Status)})
		}
		record, finishErr := journal.Finish(*ticket, &layoutstore.FinishResult{OperationID: result.OperationID, Rows: rows})
		if finishErr != nil {
			warning := recordWarning
			result.RecordWarning = &warning
		} else {
			recordID := record.ID
			result.RecordID = &recordID
		}
	}
	return result, nil
}

// Undo keeps only changes whose original screen is still connected.
func (s *Store) Undo(operationID string, forceIDs []string, displays []DisplayArea) (ResultDto, error) {
	if s.operation == nil || s.operation.ID != operationID {
		return ResultDto{}, errors.New("此操作已失效，仅可撤销最近一次排列")
	}
	operation := s.operation
	if err := checkForced(operation, forceIDs); err != nil {
		return ResultDto{}, err
	}
	allowed := make([]Change, 0, len(operation.Changes))
	blocked := make([]Change, 0, len(operation.Changes))
	for _, change := range operation.Changes {
		connected := false
		for _, display := range displays {
			a := display.Rect
			b := change.Before
			if minFloat(a.X+a.Width, b.X+b.Width) > maxFloat(a.X, b.X) && minFloat(a.Y+a.Height, b.Y+b.Height) > maxFloat(a.Y, b.Y) {
				connected = true
				break
			}
		}
		if connected {
			allowed = append(allowed, change)
		} else {
			blocked = append(blocked, change)
		}
	}
	operation.Changes = allowed
	filtered := make([]string, 0, len(forceIDs))
	for _, id := range forceIDs {
		for _, change := range operation.Changes {
			if change.ID == id {
				filtered = append(filtered, id)
				break
			}
		}
	}
	result, err := UndoOnDisplays(operation, filtered, displays)
	if err != nil {
		return ResultDto{}, err
	}
	for _, change := range blocked {
		result.Windows = append(result.Windows, Row{WindowID: change.ID, Status: StatusFailed, Reason: reasonPtr("原位置所在屏幕不可用，重新连接后可重试")})
		operation.Changes = append(operation.Changes, change)
	}
	result.UndoAvailable = len(operation.Changes) > 0
	return result, nil
}

func checkForced(operation *Operation, forceIDs []string) error {
	for _, id := range forceIDs {
		if !operation.Conflicts[id] {
			return errors.New("请先查看撤销冲突，再选择要恢复的窗口")
		}
	}
	return nil
}

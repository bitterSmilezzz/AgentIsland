package layout

import "errors"

// Handle is the native seam: inspect before any write, then report the actual
// rectangle. Writes may partially succeed.
type Handle interface {
	CollisionDomain() (*Domain, bool)
	Inspect() (WindowCandidate, InspectError)
	Write(target Rect) WriteResult
}

type InspectError struct {
	Reason string
	Gone   bool
}

type WriteResult struct {
	Actual *Rect   `json:"actual"`
	Error  *string `json:"error"`
}

type Status string

const (
	StatusApplied  Status = "applied"
	StatusFailed   Status = "failed"
	StatusSkipped  Status = "skipped"
	StatusRestored Status = "restored"
	StatusConflict Status = "conflict"
)

type Row struct {
	WindowID   string  `json:"window_id"`
	Status     Status  `json:"status"`
	Reason     *string `json:"reason"`
	ActualRect *Rect   `json:"actual_rect"`
}

type ResultDto struct {
	OperationID   string  `json:"operation_id"`
	Windows       []Row   `json:"windows"`
	UndoAvailable bool    `json:"undo_available"`
	RecordID      *string `json:"record_id"`
	RecordWarning *string `json:"record_warning"`
}

type Change struct {
	ID     string
	Handle Handle
	Before Rect
	Actual Rect
}

type Operation struct {
	ID           string
	Changes      []Change
	Conflicts    map[string]bool
	participants []Handle
}

type Selected struct {
	Handle    Handle
	Placement Placement
}

func reasonPtr(text string) *string { return &text }

func prepare(selected []Selected) ([]WindowCandidate, error) {
	candidates := make([]WindowCandidate, 0, len(selected))
	for _, item := range selected {
		candidate, failure := item.Handle.Inspect()
		if failure.Reason != "" {
			return nil, errors.New(failure.Reason)
		}
		if candidate.WindowID != item.Placement.WindowID {
			return nil, errors.New("窗口身份已变化，请重新读取")
		}
		if err := Verify(candidate, item.Placement.Before, item.Placement.Target); err != nil {
			return nil, err
		}
		candidates = append(candidates, candidate)
	}
	return candidates, nil
}

func ApplyOnDisplays(selected []Selected, displays []DisplayArea, obstacles []Obstacle) (ResultDto, Operation, error) {
	candidates, err := prepare(selected)
	if err != nil {
		return ResultDto{}, Operation{}, err
	}
	placements := make([]Placement, 0, len(selected))
	domains := make([]*Domain, len(selected))
	for index, item := range selected {
		placements = append(placements, item.Placement)
		if domain, ok := item.Handle.CollisionDomain(); ok {
			domains[index] = domain
		}
	}
	plan, err := Build(placements, candidates, domains, displays, obstacles)
	if err != nil {
		return ResultDto{}, Operation{}, err
	}
	dto, operation := perform(selected, plan)
	return dto, operation, nil
}

func inspectStep(handle Handle, placement Placement, before, target Rect) (*WindowCandidate, *string) {
	candidate, failure := handle.Inspect()
	if failure.Reason != "" {
		return nil, reasonPtr(failure.Reason)
	}
	if candidate.WindowID != placement.WindowID {
		return nil, reasonPtr("窗口身份已变化")
	}
	if err := Verify(candidate, before, target); err != nil {
		return nil, reasonPtr(err.Error())
	}
	return &candidate, nil
}

func perform(selected []Selected, plan []Step) (ResultDto, Operation) {
	id, _ := randomUUID()
	changes := make([]*Change, len(selected))
	rows := make([]*Row, len(selected))
	hasStaging := false
	for _, step := range plan {
		if step.Temporary {
			hasStaging = true
		}
	}
	for _, step := range plan {
		item := selected[step.Index]
		candidate, failure := inspectStep(item.Handle, item.Placement, step.Before, step.Target)
		if failure != nil {
			rows[step.Index] = &Row{WindowID: item.Placement.WindowID, Status: StatusSkipped, Reason: failure}
			if hasStaging {
				break
			}
			continue
		}
		if Matches(candidate.Rect, step.Target) {
			if !step.Temporary {
				rows[step.Index] = &Row{WindowID: item.Placement.WindowID, Status: StatusSkipped, Reason: reasonPtr("窗口已在目标位置"), ActualRect: &candidate.Rect}
			}
			continue
		}
		written := item.Handle.Write(step.Target)
		if written.Actual != nil && !written.Actual.Valid() {
			written.Actual = nil
		}
		if written.Actual != nil && !Matches(*written.Actual, item.Placement.Before) {
			changes[step.Index] = &Change{ID: item.Placement.WindowID, Handle: item.Handle, Before: item.Placement.Before, Actual: *written.Actual}
		}
		applied := written.Error == nil && written.Actual != nil && Matches(*written.Actual, step.Target)
		if !applied || !step.Temporary {
			row := Row{WindowID: item.Placement.WindowID, Status: StatusApplied, ActualRect: written.Actual}
			if !applied {
				row.Status = StatusFailed
				if written.Error != nil {
					row.Reason = written.Error
				} else if written.Actual == nil {
					row.Reason = reasonPtr("调整后无法读取位置，请在工具中核对")
				} else {
					row.Reason = reasonPtr("工具未采用目标尺寸，请在工具中核对")
				}
			}
			rows[step.Index] = &row
		}
		if !applied && hasStaging {
			break
		}
	}
	windows := make([]Row, len(selected))
	for index := range selected {
		if rows[index] != nil {
			windows[index] = *rows[index]
			continue
		}
		row := Row{WindowID: selected[index].Placement.WindowID}
		if changes[index] != nil {
			row.Status = StatusFailed
			row.Reason = reasonPtr("窗口交换未完成，保留本次撤销；请核对实际位置")
			actual := changes[index].Actual
			row.ActualRect = &actual
		} else {
			row.Status = StatusSkipped
			row.Reason = reasonPtr("其他窗口调整未完成，已停止此次交换")
		}
		windows[index] = row
	}
	operationChanges := make([]Change, 0, len(changes))
	for _, change := range changes {
		if change != nil {
			operationChanges = append(operationChanges, *change)
		}
	}
	participants := make([]Handle, 0, len(selected))
	for _, item := range selected {
		participants = append(participants, item.Handle)
	}
	dto := ResultDto{OperationID: id, Windows: windows, UndoAvailable: len(operationChanges) > 0}
	operation := Operation{ID: id, Changes: operationChanges, Conflicts: map[string]bool{}, participants: participants}
	return dto, operation
}

func UndoOnDisplays(operation *Operation, forceIDs []string, displays []DisplayArea) (ResultDto, error) {
	for _, id := range forceIDs {
		if !operation.Conflicts[id] {
			return ResultDto{}, errors.New("请先查看撤销冲突，再选择要恢复的窗口")
		}
	}
	rows := make([]*Row, len(operation.Changes))
	eligible := make([]Selected, 0, len(operation.Changes))
	indices := make([]int, 0, len(operation.Changes))
	fixed := make([]Obstacle, 0, len(operation.participants))
	removable := map[int]bool{}
	for index, change := range operation.Changes {
		row := Row{WindowID: change.ID, Status: StatusFailed}
		candidate, failure := change.Handle.Inspect()
		if failure.Reason != "" {
			if failure.Gone {
				row.Status = StatusSkipped
				row.Reason = reasonPtr(failure.Reason)
				removable[index] = true
			} else {
				row.Reason = reasonPtr(failure.Reason)
			}
			rows[index] = &row
			continue
		}
		actual := candidate.Rect
		row.ActualRect = &actual
		switch {
		case candidate.WindowID != change.ID:
			row.Status = StatusSkipped
			row.Reason = reasonPtr("窗口身份已变化")
			removable[index] = true
		case Matches(candidate.Rect, change.Before):
			row.Status = StatusRestored
			row.Reason = reasonPtr("窗口已恢复")
			removable[index] = true
		case !Matches(candidate.Rect, change.Actual) && !containsText(forceIDs, change.ID):
			operation.Conflicts[change.ID] = true
			row.Status = StatusConflict
			row.Reason = reasonPtr("窗口之后被调整，确认后才能覆盖恢复")
		default:
			if err := Verify(candidate, candidate.Rect, change.Before); err != nil {
				row.Reason = reasonPtr(err.Error())
			} else {
				indices = append(indices, index)
				eligible = append(eligible, Selected{Handle: change.Handle, Placement: Placement{WindowID: change.ID, Before: candidate.Rect, Target: change.Before}})
				rows[index] = &row
			}
		}
		if domain, ok := change.Handle.CollisionDomain(); ok {
			fixed = append(fixed, Obstacle{Domain: *domain, Bounds: candidate.Rect})
		}
		rows[index] = &row
	}
	for _, handle := range operation.participants {
		if candidate, failure := handle.Inspect(); failure.Reason == "" {
			covered := false
			for _, item := range eligible {
				if item.Placement.WindowID == candidate.WindowID {
					covered = true
				}
			}
			if !covered {
				if domain, ok := handle.CollisionDomain(); ok {
					fixed = append(fixed, Obstacle{Domain: *domain, Bounds: candidate.Rect})
				}
			}
		}
	}
	observed := map[string]Rect{}
	if len(eligible) > 0 {
		dto, partial, err := ApplyOnDisplays(eligible, displays, fixed)
		if err != nil {
			for local, index := range indices {
				before := eligible[local].Placement.Before
				rows[index] = &Row{WindowID: operation.Changes[index].ID, Status: StatusFailed, Reason: reasonPtr(err.Error()), ActualRect: &before}
			}
		} else {
			for _, change := range partial.Changes {
				observed[change.ID] = change.Actual
			}
			for offset, row := range dto.Windows {
				index := indices[offset]
				if row.Status == StatusApplied || (row.Status == StatusSkipped && row.ActualRect != nil && Matches(*row.ActualRect, operation.Changes[index].Before)) {
					row.Status = StatusRestored
					removable[index] = true
				} else if row.Status == StatusSkipped {
					candidate, failure := operation.Changes[index].Handle.Inspect()
					if failure.Reason != "" && failure.Gone {
						removable[index] = true
					} else if failure.Reason == "" && candidate.WindowID != operation.Changes[index].ID {
						removable[index] = true
					} else {
						row.Status = StatusFailed
					}
				}
				if row.ActualRect != nil {
					observed[row.WindowID] = *row.ActualRect
				}
				rows[index] = &row
			}
		}
	}
	remaining := make([]Change, 0, len(operation.Changes))
	for index, change := range operation.Changes {
		if removable[index] {
			delete(operation.Conflicts, change.ID)
			continue
		}
		if actual, ok := observed[change.ID]; ok {
			change.Actual = actual
		}
		remaining = append(remaining, change)
	}
	operation.Changes = remaining
	if len(operation.Changes) == 0 {
		operation.participants = nil
	}
	windows := make([]Row, len(rows))
	for index, row := range rows {
		windows[index] = *row
	}
	return ResultDto{OperationID: operation.ID, Windows: windows, UndoAvailable: len(operation.Changes) > 0}, nil
}

func containsText(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

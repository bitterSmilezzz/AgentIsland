package layout

import "testing"

type fakeState struct {
	candidate   WindowCandidate
	writes      int
	partial     bool
	dead        bool
	unavailable bool
}

type fake struct{ state *fakeState }

func (f fake) CollisionDomain() (*Domain, bool) { return nil, false }

func (f fake) Inspect() (WindowCandidate, InspectError) {
	if f.state.dead {
		return WindowCandidate{}, InspectError{Reason: "窗口已关闭", Gone: true}
	}
	if f.state.unavailable {
		return WindowCandidate{}, InspectError{Reason: "工具未响应"}
	}
	return f.state.candidate, InspectError{}
}

func (f fake) Write(target Rect) WriteResult {
	f.state.writes++
	if f.state.partial {
		f.state.candidate.Rect.X = target.X
	} else {
		f.state.candidate.Rect = target
	}
	actual := f.state.candidate.Rect
	result := WriteResult{Actual: &actual}
	if f.state.partial {
		reason := "尺寸被拒绝"
		result.Error = &reason
	}
	return result
}

func execItem(id string) (fake, Selected) {
	before := Rect{X: 20, Y: 30, Width: 600, Height: 400}
	target := Rect{X: 0, Y: 25, Width: 750, Height: 850}
	candidate := WindowCandidate{WindowID: id, AgentID: "fixture", Application: "Tool", Title: "same", Rect: before, Movable: true, Resizable: true}
	state := &fakeState{candidate: candidate}
	return fake{state: state}, Selected{Handle: fake{state: state}, Placement: Placement{WindowID: id, Before: before, Target: target}}
}

func TestPreflightDriftPreventsEveryWrite(t *testing.T) {
	a, itemA := execItem("a")
	b, itemB := execItem("b")
	b.state.candidate.Rect.X += 20
	if _, _, err := ApplyOnDisplays([]Selected{itemA, itemB}, nil, nil); err == nil {
		t.Fatal("drift accepted")
	}
	if a.state.writes != 0 {
		t.Fatalf("writes: %d", a.state.writes)
	}
}

func TestPartialFailureIsReportedAndUndoable(t *testing.T) {
	a, itemA := execItem("a")
	b, itemB := execItem("b")
	b.state.partial = true
	dto, operation, err := ApplyOnDisplays([]Selected{itemA, itemB}, nil, nil)
	if err != nil || dto.Windows[0].Status != StatusApplied || dto.Windows[1].Status != StatusFailed || len(operation.Changes) != 2 {
		t.Fatalf("apply: %+v %+v %v", dto, operation, err)
	}
	b.state.partial = false
	restored, err := UndoOnDisplays(&operation, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range restored.Windows {
		if row.Status != StatusRestored {
			t.Fatalf("undo: %+v", restored)
		}
	}
	if restored.UndoAvailable {
		t.Fatal("undo remained available")
	}
	_ = a
}

func TestUserDriftRequiresConflictThenConfirmation(t *testing.T) {
	a, item := execItem("a")
	_, operation, err := ApplyOnDisplays([]Selected{item}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.state.candidate.Rect.X = 50
	if _, err := UndoOnDisplays(&operation, []string{"a"}, nil); err == nil {
		t.Fatal("forced undo without conflict accepted")
	}
	conflict, err := UndoOnDisplays(&operation, nil, nil)
	if err != nil || conflict.Windows[0].Status != StatusConflict || a.state.writes != 1 {
		t.Fatalf("conflict: %+v %v writes=%d", conflict, err, a.state.writes)
	}
	restored, err := UndoOnDisplays(&operation, []string{"a"}, nil)
	if err != nil || restored.Windows[0].Status != StatusRestored {
		t.Fatalf("forced restore: %+v %v", restored, err)
	}
}

func TestClosedObjectIsSkippedWithoutReplacementWrites(t *testing.T) {
	a, item := execItem("a")
	_, operation, err := ApplyOnDisplays([]Selected{item}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.state.dead = true
	result, err := UndoOnDisplays(&operation, nil, nil)
	if err != nil || result.Windows[0].Status != StatusSkipped || a.state.writes != 1 || result.UndoAvailable {
		t.Fatalf("closed: %+v %v writes=%d", result, err, a.state.writes)
	}
}

func TestTransientUnavailabilityKeepsUndoForRetry(t *testing.T) {
	a, item := execItem("a")
	_, operation, err := ApplyOnDisplays([]Selected{item}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.state.unavailable = true
	result, err := UndoOnDisplays(&operation, nil, nil)
	if err != nil || result.Windows[0].Status != StatusFailed || !result.UndoAvailable {
		t.Fatalf("unavailable: %+v %v", result, err)
	}
	a.state.unavailable = false
	result, err = UndoOnDisplays(&operation, nil, nil)
	if err != nil || result.Windows[0].Status != StatusRestored {
		t.Fatalf("retry: %+v %v", result, err)
	}
}

func TestDifferentIdentityCannotPassGeometryChecks(t *testing.T) {
	a, item := execItem("a")
	a.state.candidate.WindowID = "replacement"
	if _, _, err := ApplyOnDisplays([]Selected{item}, nil, nil); err == nil {
		t.Fatal("replacement accepted")
	}
	if a.state.writes != 0 {
		t.Fatalf("writes: %d", a.state.writes)
	}
}

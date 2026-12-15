// Package windowvisibility corroborates a retained accessibility object with
// visible window metadata. Titles never participate. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/window_visibility.rs.
//
// Given a process id and an expected rectangle, it answers which visible
// window id (if any) is that same window. It refuses rather than guesses when
// the window is closed, foreign, hidden, or ambiguous.
package windowvisibility

import (
	"errors"
	"math"
)

// Rect is a window rectangle in screen points.
type Rect struct {
	X, Y, Width, Height float64
}

// VisibleWindow is one visible window as reported by the window server.
type VisibleWindow struct {
	Owner  int32
	ID     uint32
	Bounds Rect
}

var (
	ErrNotMember        = errors.New("window_closed_or_foreign_tool")
	ErrAmbiguousAX      = errors.New("ambiguous_ax_geometry")
	ErrNotVisible       = errors.New("window_not_visible_or_unknown")
	ErrAmbiguousVisible = errors.New("ambiguous_window_visibility")
)

func matches(a, b Rect) bool {
	for _, delta := range []float64{a.X - b.X, a.Y - b.Y, a.Width - b.Width, a.Height - b.Height} {
		if math.IsNaN(delta) || math.IsInf(delta, 0) || math.Abs(delta) > 1 {
			return false
		}
	}
	return true
}

// MatchID returns the visible window id matching the retained AX object.
//
//   - axMember false: the window is closed or belongs to another tool.
//   - sameAXGeometry != 1: overlapping windows make the geometry ambiguous.
//   - no visible window of this owner with the same rectangle: not visible.
//   - more than one: visibility cannot be verified uniquely.
func MatchID(pid int32, rect Rect, axMember bool, sameAXGeometry int, visible []VisibleWindow) (uint32, error) {
	if !axMember {
		return 0, ErrNotMember
	}
	if sameAXGeometry != 1 {
		return 0, ErrAmbiguousAX
	}
	var found uint32
	hits := 0
	for _, w := range visible {
		if w.Owner != pid || !matches(w.Bounds, rect) {
			continue
		}
		hits++
		if hits == 1 {
			found = w.ID
		}
	}
	if hits == 0 {
		return 0, ErrNotVisible
	}
	if hits > 1 {
		return 0, ErrAmbiguousVisible
	}
	return found, nil
}

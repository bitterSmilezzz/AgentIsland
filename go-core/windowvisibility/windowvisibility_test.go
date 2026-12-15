package windowvisibility

import (
	"errors"
	"math"
	"testing"
)

func rect() Rect { return Rect{X: -1200, Y: 24, Width: 700, Height: 800} }

func TestVisibleMatchRequiresOwnerMemberAndUniqueAXGeometry(t *testing.T) {
	visible := []VisibleWindow{{Owner: 10, ID: 7, Bounds: rect()}}
	id, err := MatchID(10, rect(), true, 1, visible)
	if err != nil || id != 7 {
		t.Fatalf("%d %v", id, err)
	}
	if _, err := MatchID(11, rect(), true, 1, visible); !errors.Is(err, ErrNotVisible) {
		t.Fatalf("wrong owner: %v", err)
	}
	if _, err := MatchID(10, rect(), false, 1, visible); !errors.Is(err, ErrNotMember) {
		t.Fatalf("not a member: %v", err)
	}
	if _, err := MatchID(10, rect(), true, 2, visible); !errors.Is(err, ErrAmbiguousAX) {
		t.Fatalf("ambiguous ax geometry: %v", err)
	}
}

func TestHiddenAndAmbiguousVisibleWindowsDoNotGetAnIdentity(t *testing.T) {
	if _, err := MatchID(10, rect(), true, 1, nil); !errors.Is(err, ErrNotVisible) {
		t.Fatalf("hidden: %v", err)
	}
	both := []VisibleWindow{{Owner: 10, ID: 7, Bounds: rect()}, {Owner: 10, ID: 8, Bounds: rect()}}
	if _, err := MatchID(10, rect(), true, 1, both); !errors.Is(err, ErrAmbiguousVisible) {
		t.Fatalf("two visible candidates: %v", err)
	}
}

func TestRectangleMatchToleranceIsOnePointAndFinite(t *testing.T) {
	base := rect()
	if _, err := MatchID(10, Rect{X: -1199, Y: 24, Width: 700, Height: 800}, true, 1, []VisibleWindow{{Owner: 10, ID: 7, Bounds: base}}); err != nil {
		t.Fatalf("1-point difference must match: %v", err)
	}
	if _, err := MatchID(10, Rect{X: -1198, Y: 24, Width: 700, Height: 800}, true, 1, []VisibleWindow{{Owner: 10, ID: 7, Bounds: base}}); !errors.Is(err, ErrNotVisible) {
		t.Fatalf("2-point difference must not match: %v", err)
	}
	nan := math.NaN()
	if _, err := MatchID(10, Rect{X: nan, Y: 24, Width: 700, Height: 800}, true, 1, []VisibleWindow{{Owner: 10, ID: 7, Bounds: base}}); !errors.Is(err, ErrNotVisible) {
		t.Fatalf("NaN must not match: %v", err)
	}
}

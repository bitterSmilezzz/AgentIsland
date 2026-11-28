package placement

import (
	"math"
	"testing"
)

func area(x, y, w, h float64) Area { return Area{X: x, Y: y, W: w, H: h} }

func TestSidebarSpansWorkAreaHeightOnItsSide(t *testing.T) {
	work := area(0, 0, 1440, 900)
	if got := SidebarFrame(Right, 360, work); got != (Frame{X: 1080, Y: 0, W: 360, H: 900}) {
		t.Fatalf("right sidebar: %+v", got)
	}
	if got := SidebarFrame(Left, 360, work); got != (Frame{X: 0, Y: 0, W: 360, H: 900}) {
		t.Fatalf("left sidebar: %+v", got)
	}
	if got := SidebarFrame(Right, 300, area(100, 50, 1000, 700)); got != (Frame{X: 800, Y: 50, W: 300, H: 700}) {
		t.Fatalf("offset work area: %+v", got)
	}
}

func TestTopAndBottomSidebarsFallBackToTheRight(t *testing.T) {
	work := area(0, 0, 1440, 900)
	right := SidebarFrame(Right, 360, work)
	if SidebarFrame(Top, 360, work) != right || SidebarFrame(Bottom, 360, work) != right {
		t.Fatal("vertical edges must resolve to the right side")
	}
}

func TestSidebarWidthIsClampedAndNeverWiderThanTheWorkArea(t *testing.T) {
	if got := SidebarFrame(Right, 5000, area(0, 0, 1440, 900)); got.W != MaxSidebarWidth {
		t.Fatalf("upper bound: %v", got.W)
	}
	if got := SidebarFrame(Right, 10, area(0, 0, 1440, 900)); got.W != MinSidebarWidth {
		t.Fatalf("lower bound: %v", got.W)
	}
	narrow := area(0, 0, 220, 600)
	if got := SidebarFrame(Right, 360, narrow); got.W != 220 || got.X != 0 {
		t.Fatalf("narrow work area: %+v", got)
	}
	if got := SidebarFrame(Left, 360, narrow); got.W != 220 || got.X != 0 {
		t.Fatalf("narrow left: %+v", got)
	}
}

func TestClampHandlesNaNAndInfinitiesExplicitly(t *testing.T) {
	cases := []struct{ raw, want float64 }{
		{360, 360},
		{0, MinSidebarWidth},
		{-1, MinSidebarWidth},
		{9999, MaxSidebarWidth},
		{280, 280},
		{719.5, 719.5},
		{math.NaN(), DefaultSidebarWidth},
		{math.Inf(1), MaxSidebarWidth},
		{math.Inf(-1), MinSidebarWidth},
	}
	for _, test := range cases {
		if got := ClampSidebarWidth(test.raw); got != test.want {
			t.Fatalf("clamp(%v) = %v, want %v", test.raw, got, test.want)
		}
	}
	if !(DefaultSidebarWidth >= MinSidebarWidth && DefaultSidebarWidth <= MaxSidebarWidth) {
		t.Fatal("default width escaped the allowed range")
	}
}

func TestPlaceWithCentersOnEachEdge(t *testing.T) {
	work := area(100, 40, 1600, 1000)
	w, h := 300.0, 400.0
	left, top := PlaceWith(Top, 0.5, w, h, work)
	if math.Abs(left-(work.X+work.W/2-w/2)) > 1e-9 || math.Abs(top-work.Y) > 1e-9 {
		t.Fatalf("top: %v %v", left, top)
	}
	left, top = PlaceWith(Bottom, 0.5, w, h, work)
	if math.Abs(top-(work.Y+work.H-h)) > 1e-9 {
		t.Fatalf("bottom: %v", top)
	}
	left, top = PlaceWith(Left, 0.5, w, h, work)
	if math.Abs(left-work.X) > 1e-9 || math.Abs(top-(work.Y+work.H/2-h/2)) > 1e-9 {
		t.Fatalf("left: %v %v", left, top)
	}
	left, top = PlaceWith(Right, 0.5, w, h, work)
	if math.Abs(left-(work.X+work.W-w)) > 1e-9 {
		t.Fatalf("right: %v", left)
	}
}

func TestAnchorMovesAlongTheEdge(t *testing.T) {
	work := area(100, 40, 1600, 1000)
	a, _ := PlaceWith(Top, 0, 300, 400, work)
	b, _ := PlaceWith(Top, 0.5, 300, 400, work)
	c, _ := PlaceWith(Top, 1, 300, 400, work)
	if !(a < b && b < c) {
		t.Fatalf("anchor ignored: %v %v %v", a, b, c)
	}
}

func TestOversizedWindowClampsToOriginWithoutNaN(t *testing.T) {
	work := area(100, 40, 1600, 1000)
	left, top := PlaceWith(Top, 0.5, 5000, 5000, work)
	if math.IsNaN(left) || math.IsNaN(top) {
		t.Fatal("oversized placement produced NaN")
	}
	if left < work.X || top < work.Y {
		t.Fatalf("oversized window left the work area: %v %v", left, top)
	}
	left, top = PlaceWith(Bottom, 0.5, 300, 400, area(0, 0, 0, 0))
	if math.IsNaN(left) || math.IsNaN(top) {
		t.Fatal("zero work area produced NaN")
	}
	for _, anchor := range []float64{-5, -0.1, 1.1, 9} {
		left, top := PlaceWith(Top, anchor, 300, 400, work)
		if left < work.X-1e-9 || left > work.X+work.W-300+1e-9 || top < work.Y-1e-9 || top > work.Y+work.H-400+1e-9 {
			t.Fatalf("anchor %v escaped: %v %v", anchor, left, top)
		}
	}
}

func TestNearestEdgePicksTheClosestSideAndKeepsTheAnchor(t *testing.T) {
	work := area(0, 0, 1000, 800)
	if edge, anchor := NearestEdge(20, 400, work); edge != Left || math.Abs(anchor-0.5) > 1e-9 {
		t.Fatalf("left: %v %v", edge, anchor)
	}
	if edge, _ := NearestEdge(980, 400, work); edge != Right {
		t.Fatalf("right: %v", edge)
	}
	if edge, _ := NearestEdge(500, 20, work); edge != Top {
		t.Fatalf("top: %v", edge)
	}
	if edge, _ := NearestEdge(500, 780, work); edge != Bottom {
		t.Fatalf("bottom: %v", edge)
	}
	if _, anchor := NearestEdge(500, 400, area(0, 0, 0, 0)); anchor != 0.5 {
		t.Fatalf("empty work area anchor: %v", anchor)
	}
	if edge, anchor := NearestEdge(980, 700, work); edge != Right || anchor < 0.86 || anchor > 0.89 {
		t.Fatalf("right anchor must follow the drop point: %v %v", edge, anchor)
	}
	if edge, anchor := NearestEdge(500, 100, work); edge != Top || anchor < 0.49 || anchor > 0.51 {
		t.Fatalf("top anchor must follow the drop point: %v %v", edge, anchor)
	}
}

func TestParseEdgeMatchesRustFallbacks(t *testing.T) {
	for raw, want := range map[string]DockEdge{"top": Top, "bottom": Bottom, "left": Left, "right": Right, "": Top, "TOP": Top} {
		if got := ParseEdge(raw); got != want {
			t.Fatalf("ParseEdge(%q) = %v", raw, got)
		}
	}
	for raw, want := range map[string]DockEdge{"left": Left, "right": Right, "top": Right, "": Right} {
		if got := SidebarEdge(raw); got != want {
			t.Fatalf("SidebarEdge(%q) = %v", raw, got)
		}
	}
}

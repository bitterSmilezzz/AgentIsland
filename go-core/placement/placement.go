package placement

// Area is a logical (DPI-scaled) rectangle: x, y, width, height.
// Rust keeps these as a five-tuple with scale; Go keeps scale out of the math
// because every value here is already logical and callers divide once.
type Area struct {
	X float64
	Y float64
	W float64
	H float64
}

// Frame is one window frame request in logical coordinates.
type Frame struct {
	X float64
	Y float64
	W float64
	H float64
}

const (
	// MinSidebarWidth keeps a readable column; MaxSidebarWidth keeps the panel
	// from covering the screen. DefaultWidth is what the first open looks like.
	MinSidebarWidth     = 280.0
	MaxSidebarWidth     = 720.0
	DefaultSidebarWidth = 420.0
)

// DockEdge is the side the island sticks to.
type DockEdge string

const (
	Top    DockEdge = "top"
	Bottom DockEdge = "bottom"
	Left   DockEdge = "left"
	Right  DockEdge = "right"
)

// ParseEdge matches Rust DockEdge::parse: anything unknown falls back to top.
func ParseEdge(raw string) DockEdge {
	switch raw {
	case "bottom":
		return Bottom
	case "left":
		return Left
	case "right":
		return Right
	default:
		return Top
	}
}

// SidebarEdge matches Rust sidebar parsing: only an explicit left stays left.
func SidebarEdge(raw string) DockEdge {
	if raw == "left" {
		return Left
	}
	return Right
}

// ClampSidebarWidth pins a remembered width into the usable range. NaN falls
// back to the default (NaN defeats clamp); infinities take the nearest bound.
func ClampSidebarWidth(width float64) float64 {
	if isNaN(width) {
		return DefaultSidebarWidth
	}
	if isInf(width, 1) {
		return MaxSidebarWidth
	}
	if isInf(width, -1) {
		return MinSidebarWidth
	}
	if width < MinSidebarWidth {
		return MinSidebarWidth
	}
	if width > MaxSidebarWidth {
		return MaxSidebarWidth
	}
	return width
}

// SidebarFrame spans the work area height on the docked side. Top and bottom
// fall back to the right side: a sidebar has no vertical variants, and odd
// geometry is harder to diagnose than one explicit rule.
func SidebarFrame(edge DockEdge, width float64, area Area) Frame {
	width = ClampSidebarWidth(width)
	if width > area.W {
		width = area.W
	}
	x := area.X
	if edge != Left {
		x = area.X + area.W - width
	}
	return Frame{X: x, Y: area.Y, W: width, H: area.H}
}

// PlaceWith is the shared anchor model: the window centre sits at
// anchor × work area along the edge, and never leaves the work area.
func PlaceWith(edge DockEdge, anchor, width, height float64, area Area) (float64, float64) {
	var x, y float64
	switch edge {
	case Bottom:
		x = area.X + anchor*area.W - width/2
		y = area.Y + area.H - height
	case Left:
		x = area.X
		y = area.Y + anchor*area.H - height/2
	case Right:
		x = area.X + area.W - width
		y = area.Y + anchor*area.H - height/2
	default:
		x = area.X + anchor*area.W - width/2
		y = area.Y
	}
	if area.W > width {
		x = clampValue(x, area.X, area.X+area.W-width)
	} else {
		// Wider than the work area: still pin the left edge so the window cannot
		// land off-screen with a negative coordinate.
		if x < area.X {
			x = area.X
		}
	}
	if area.H > height {
		y = clampValue(y, area.Y, area.Y+area.H-height)
	} else if y < area.Y {
		y = area.Y
	}
	return x, y
}

// NearestEdge picks the closest work-area side for a window centre and the
// anchor that keeps it where the user dropped it.
func NearestEdge(centerX, centerY float64, area Area) (DockEdge, float64) {
	dTop := centerY - area.Y
	dBottom := area.Y + area.H - centerY
	dLeft := centerX - area.X
	dRight := area.X + area.W - centerX
	min := minValue(minValue(dTop, dBottom), minValue(dLeft, dRight))
	switch {
	case equal(min, dTop):
		return Top, ratio(centerX-area.X, area.W)
	case equal(min, dBottom):
		return Bottom, ratio(centerX-area.X, area.W)
	case equal(min, dLeft):
		return Left, ratio(centerY-area.Y, area.H)
	default:
		return Right, ratio(centerY-area.Y, area.H)
	}
}

func ratio(value, span float64) float64 {
	if span <= 0 || isNaN(span) {
		return 0.5
	}
	return clampValue(value/span, 0, 1)
}

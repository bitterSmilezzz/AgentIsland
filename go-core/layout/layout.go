package layout

import (
	"errors"
	"math"
)

const (
	MaxWindows = 16
	MaxGap     = 64.0
)

type Rect struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

func (r Rect) Valid() bool {
	for _, value := range []float64{r.X, r.Y, r.Width, r.Height, r.X + r.Width, r.Y + r.Height} {
		if math.IsInf(value, 0) || math.IsNaN(value) {
			return false
		}
	}
	return r.Width > 0 && r.Height > 0
}

type DisplayArea struct {
	ScreenID string  `json:"screen_id"`
	Rect     Rect    `json:"rect"`
	Scale    float64 `json:"scale"`
}

type WindowCandidate struct {
	WindowID    string      `json:"window_id"`
	AgentID     string      `json:"agent_id"`
	Application string      `json:"application"`
	Title       string      `json:"title"`
	ScreenID    *string     `json:"screen_id"`
	Rect        Rect        `json:"rect"`
	Movable     bool        `json:"movable"`
	Resizable   bool        `json:"resizable"`
	Restriction *string     `json:"restriction"`
	MinimumSize *[2]float64 `json:"minimum_size"`
}

type Template string

const (
	SideBySide Template = "side_by_side"
	MainAndTwo Template = "main_and_two"
	Grid       Template = "grid"
)

type Placement struct {
	WindowID    string  `json:"window_id"`
	Before      Rect    `json:"before"`
	Target      Rect    `json:"target"`
	Restriction *string `json:"restriction"`
}

type Geometry struct {
	ScreenID   string      `json:"screen_id"`
	Template   Template    `json:"template"`
	Gap        float64     `json:"gap"`
	Placements []Placement `json:"placements"`
	Applicable bool        `json:"applicable"`
}

// PreviewGeometry computes bounded target rectangles in logical points. It
// never mutates a window and keeps explicit selection order.
func PreviewGeometry(display DisplayArea, windows []WindowCandidate, template Template, gap float64) (Geometry, error) {
	if display.ScreenID == "" || !display.Rect.Valid() || math.IsInf(display.Scale, 0) || math.IsNaN(display.Scale) || display.Scale <= 0 {
		return Geometry{}, errors.New("屏幕工作区无效，请重新读取屏幕")
	}
	if math.IsInf(gap, 0) || math.IsNaN(gap) || gap < 0 || gap > MaxGap {
		return Geometry{}, errors.New("窗口间距应在 0–64 点之间")
	}
	if len(windows) == 0 || len(windows) > MaxWindows {
		return Geometry{}, errors.New("请选择 1–16 个窗口")
	}
	if template == SideBySide && len(windows) != 2 {
		return Geometry{}, errors.New("左右并排需要 2 个窗口")
	}
	if template == MainAndTwo && len(windows) != 3 {
		return Geometry{}, errors.New("主窗与辅窗需要 3 个窗口")
	}
	ids := map[string]bool{}
	for _, window := range windows {
		if window.WindowID == "" || ids[window.WindowID] || !window.Rect.Valid() {
			return Geometry{}, errors.New("窗口信息已失效，请重新选择")
		}
		ids[window.WindowID] = true
		if window.MinimumSize != nil {
			for _, value := range window.MinimumSize {
				if math.IsInf(value, 0) || math.IsNaN(value) || value <= 0 {
					return Geometry{}, errors.New("窗口信息已失效，请重新选择")
				}
			}
		}
	}
	area := display.Rect
	var targets []Rect
	switch template {
	case SideBySide:
		spans, err := split(area.X, area.Width, 2, gap)
		if err != nil {
			return Geometry{}, err
		}
		for _, span := range spans {
			targets = append(targets, Rect{X: span.start, Y: area.Y, Width: span.extent, Height: area.Height})
		}
	case MainAndTwo:
		width := area.Width - gap
		height := area.Height - gap
		if width <= 0 || height <= 0 {
			return Geometry{}, errors.New("屏幕空间不足，请减小间距")
		}
		mainWidth := width * 0.6
		sideX := area.X + mainWidth + gap
		sideWidth := area.X + area.Width - sideX
		spans, err := split(area.Y, area.Height, 2, gap)
		if err != nil {
			return Geometry{}, err
		}
		targets = append(targets,
			Rect{X: area.X, Y: area.Y, Width: mainWidth, Height: area.Height},
			Rect{X: sideX, Y: spans[0].start, Width: sideWidth, Height: spans[0].extent},
			Rect{X: sideX, Y: spans[1].start, Width: sideWidth, Height: spans[1].extent},
		)
	case Grid:
		columns := int(math.Ceil(math.Sqrt(float64(len(windows)) * area.Width / area.Height)))
		if columns < 1 {
			columns = 1
		}
		if columns > len(windows) {
			columns = len(windows)
		}
		rows := (len(windows) + columns - 1) / columns
		ys, err := split(area.Y, area.Height, rows, gap)
		if err != nil {
			return Geometry{}, err
		}
		for row, spanY := range ys {
			count := columns
			if remaining := len(windows) - row*columns; remaining < count {
				count = remaining
			}
			spans, err := split(area.X, area.Width, count, gap)
			if err != nil {
				return Geometry{}, err
			}
			for _, spanX := range spans {
				targets = append(targets, Rect{X: spanX.start, Y: spanY.start, Width: spanX.extent, Height: spanY.extent})
			}
		}
	default:
		return Geometry{}, errors.New("布局模板不受支持")
	}
	if len(targets) != len(windows) {
		return Geometry{}, errors.New("屏幕坐标无法计算布局")
	}
	for _, target := range targets {
		if !target.Valid() {
			return Geometry{}, errors.New("屏幕坐标无法计算布局")
		}
	}
	placements := make([]Placement, 0, len(windows))
	for index, window := range windows {
		target := targets[index]
		var restriction *string
		if window.Restriction != nil && *window.Restriction != "" {
			value := *window.Restriction
			restriction = &value
		} else if !window.Movable && (window.Rect.X != target.X || window.Rect.Y != target.Y) {
			value := "此窗口不能移动"
			restriction = &value
		} else if !window.Resizable && (window.Rect.Width != target.Width || window.Rect.Height != target.Height) {
			value := "此窗口不能调整大小"
			restriction = &value
		} else if window.MinimumSize != nil && (target.Width < window.MinimumSize[0] || target.Height < window.MinimumSize[1]) {
			value := "目标区域小于窗口最小尺寸"
			restriction = &value
		}
		placements = append(placements, Placement{WindowID: window.WindowID, Before: window.Rect, Target: target, Restriction: restriction})
	}
	applicable := true
	for _, placement := range placements {
		if placement.Restriction != nil {
			applicable = false
		}
	}
	return Geometry{ScreenID: display.ScreenID, Template: template, Gap: gap, Placements: placements, Applicable: applicable}, nil
}

type span struct {
	start  float64
	extent float64
}

func split(origin, extent float64, count int, gap float64) ([]span, error) {
	available := extent - gap*float64(count-1)
	if available <= 0 {
		return nil, errors.New("屏幕空间不足，请减小间距")
	}
	width := available / float64(count)
	spans := make([]span, 0, count)
	for index := 0; index < count; index++ {
		start := origin + (width+gap)*float64(index)
		end := origin + extent
		if index+1 != count {
			end = start + width
		}
		if math.IsInf(start, 0) || math.IsNaN(start) || math.IsInf(end, 0) || math.IsNaN(end) || end <= start {
			return nil, errors.New("屏幕坐标无法计算布局")
		}
		spans = append(spans, span{start: start, extent: end - start})
	}
	return spans, nil
}

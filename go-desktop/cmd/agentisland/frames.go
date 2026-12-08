package main

import (
	"errors"

	"agentisland.local/core/placement"
	"agentisland.local/desktop/internal/uiassets"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// wailsFrames implements the bridge geometry surface with Wails DIP bounds.
// Screens report DIP work areas, so no scale conversion is needed here; the
// placement math is shared with the Rust build.
type wailsFrames struct {
	app  *application.App
	name string
}

var _ uiassets.FrameControl = wailsFrames{}

func (f wailsFrames) window() *application.WebviewWindow {
	window, _ := f.app.Window.GetByName(f.name)
	view, _ := window.(*application.WebviewWindow)
	return view
}

func (f wailsFrames) Bounds() (placement.Frame, bool) {
	view := f.window()
	if view == nil {
		return placement.Frame{}, false
	}
	type frameResult struct {
		frame placement.Frame
		ok    bool
	}
	result := application.InvokeSyncWithResult(func() frameResult {
		bounds := view.Bounds()
		return frameResult{placement.Frame{X: float64(bounds.X), Y: float64(bounds.Y), W: float64(bounds.Width), H: float64(bounds.Height)}, true}
	})
	return result.frame, result.ok
}

func (f wailsFrames) SetFrame(frame placement.Frame) error {
	view := f.window()
	if view == nil {
		return errors.New("window is not available")
	}
	application.InvokeSync(func() {
		view.SetBounds(application.Rect{X: int(frame.X), Y: int(frame.Y), Width: int(frame.W), Height: int(frame.H)})
	})
	return nil
}

// chooseScreen picks the screen a placement mode names.
//
// The three modes are the settings a user can pick: put the island on a screen
// other than the built-in one, force the built-in (primary) screen, or — the
// default — the screen containing the given point. Resolution is intentionally
// forgiving: a machine with no external display falls back to the built-in one
// rather than reporting nothing, because a placement that silently does nothing
// looks like a bug to the user. When macOS reports no primary screen the first
// entry stands in; a caller that got an empty list must not reach here.
func chooseScreen(screens []*application.Screen, primary *application.Screen, mode string, x, y float64) *application.Screen {
	if len(screens) == 0 {
		return nil
	}
	chosen := primary
	if chosen == nil {
		chosen = screens[0]
	}
	switch mode {
	case "externalScreen":
		for _, screen := range screens {
			if !screen.IsPrimary {
				return screen
			}
		}
		return chosen
	case "builtInScreen", "mainScreen":
		return chosen
	default:
		for _, screen := range screens {
			area := screen.WorkArea
			if x >= float64(area.X) && x <= float64(area.X+area.Width) && y >= float64(area.Y) && y <= float64(area.Y+area.Height) {
				return screen
			}
		}
		return chosen
	}
}

func (f wailsFrames) WorkArea(mode string, x, y float64) (placement.Area, bool) {
	type areaResult struct {
		area placement.Area
		ok   bool
	}
	result := application.InvokeSyncWithResult(func() areaResult {
		screens := f.app.Screen.GetAll()
		if len(screens) == 0 {
			return areaResult{ok: false}
		}
		chosen := chooseScreen(screens, f.app.Screen.GetPrimary(), mode, x, y)
		area := chosen.WorkArea
		return areaResult{placement.Area{X: float64(area.X), Y: float64(area.Y), W: float64(area.Width), H: float64(area.Height)}, true}
	})
	return result.area, result.ok
}

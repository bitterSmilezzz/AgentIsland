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
		chosen := f.app.Screen.GetPrimary()
		if chosen == nil {
			chosen = screens[0]
		}
		switch mode {
		case "externalScreen":
			for _, screen := range screens {
				if !screen.IsPrimary {
					chosen = screen
					break
				}
			}
		case "builtInScreen", "mainScreen":
			chosen = f.app.Screen.GetPrimary()
			if chosen == nil {
				chosen = screens[0]
			}
		default:
			for _, screen := range screens {
				area := screen.WorkArea
				if x >= float64(area.X) && x <= float64(area.X+area.Width) && y >= float64(area.Y) && y <= float64(area.Y+area.Height) {
					chosen = screen
					break
				}
			}
		}
		area := chosen.WorkArea
		return areaResult{placement.Area{X: float64(area.X), Y: float64(area.Y), W: float64(area.Width), H: float64(area.Height)}, true}
	})
	return result.area, result.ok
}

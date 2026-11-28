package main

import (
	"os"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// wailsMotionWindow reports the island frame in DIP coordinates.
type wailsMotionWindow struct {
	app  *application.App
	name string
}

func (m wailsMotionWindow) Frame() (float64, float64, float64, float64, bool) {
	type frameResult struct {
		x, y, width, height float64
		visible             bool
	}
	result := application.InvokeSyncWithResult(func() frameResult {
		window, _ := m.app.Window.GetByName(m.name)
		view, _ := window.(*application.WebviewWindow)
		if view == nil {
			return frameResult{}
		}
		bounds := view.Bounds()
		return frameResult{x: float64(bounds.X), y: float64(bounds.Y), width: float64(bounds.Width), height: float64(bounds.Height), visible: view.IsVisible()}
	})
	return result.x, result.y, result.width, result.height, result.visible
}

const motionStartScript = `(() => {
  if (window.__agentIslandMotionProbeStarted || document.readyState !== 'complete'
      || !window.__TAURI__?.core?.invoke || !document.querySelector('.card [data-agent]')) return;
  window.__agentIslandMotionProbeStarted = true;
  import('/js/motion-probe.js').then(module => module.runMotionProbe()).catch(async () => {
    const invoke = window.__TAURI__.core.invoke;
    await invoke('log_from_ui', {message:'MOTION_START_FAILED: probe import or startup rejected'});
    await invoke('motion_probe_finish', {passed:false});
  });
})()`

func scheduleMotionProbe(app *application.App, started *atomic.Bool) {
	for attempt := 0; attempt < 60; attempt++ {
		if started.Load() {
			return
		}
		window, _ := app.Window.GetByName("island")
		if view, ok := window.(*application.WebviewWindow); ok && view != nil {
			view.ExecJS(motionStartScript)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !started.Load() {
		os.Exit(2)
	}
}

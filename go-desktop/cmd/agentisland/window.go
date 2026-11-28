package main

import "github.com/wailsapp/wails/v3/pkg/application"

// A named window is resolved on the UI thread for each operation. Closing a
// secondary workbench leaves the resident shell able to recreate it.
type wailsWindow struct {
	app  *application.App
	name string
}

func (w wailsWindow) current() *application.WebviewWindow {
	window, _ := w.app.Window.GetByName(w.name)
	view, _ := window.(*application.WebviewWindow)
	return view
}

func (w wailsWindow) Visible() bool {
	return application.InvokeSyncWithResult(func() bool {
		view := w.current()
		return view != nil && view.IsVisible() && !view.IsMinimised()
	})
}

func (w wailsWindow) Show() {
	application.InvokeSync(func() {
		view := w.current()
		if view == nil {
			view = w.app.Window.NewWithOptions(shellWindowOptions(w.name))
		}
		view.Show()
		if view.IsMinimised() {
			view.UnMinimise()
		}
		view.Focus()
	})
}

func (w wailsWindow) Exists() bool {
	return application.InvokeSyncWithResult(func() bool { return w.current() != nil })
}

func (w wailsWindow) Destroy() {
	application.InvokeSync(func() {
		if view := w.current(); view != nil {
			view.Close()
		}
	})
}

func (w wailsWindow) Hide() {
	application.InvokeSync(func() {
		if view := w.current(); view != nil {
			view.Hide()
		}
	})
}

func shellWindowOptions(name string) application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Name:             name,
		Title:            "AgentIsland",
		Width:            1200,
		Height:           800,
		URL:              "/?shell=" + name,
		BackgroundColour: application.NewRGB(6, 7, 15),
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 38,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
	}
}

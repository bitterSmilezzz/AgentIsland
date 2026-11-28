package main

import "github.com/wailsapp/wails/v3/pkg/application"

type wailsPicker struct {
	app  *application.App
	name string
}

func newSkillPicker(app *application.App, name string) wailsPicker {
	return wailsPicker{app: app, name: name}
}

// PickDirectory opens a directory-only panel attached to the shell window. It
// reports cancellation separately from a failure so the page can stay quiet.
func (p wailsPicker) PickDirectory(title, message string) (string, bool, error) {
	dialog := p.app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(false).
		SetTitle(title).
		SetMessage(message)
	if window, ok := p.app.Window.Get(p.name); ok {
		dialog.AttachToWindow(window)
	}
	path, err := dialog.PromptForSingleSelection()
	if err != nil {
		return "", false, err
	}
	return path, path != "", nil
}

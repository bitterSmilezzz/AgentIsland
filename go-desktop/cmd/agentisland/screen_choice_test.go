package main

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func screen(isPrimary bool, area application.Rect) *application.Screen {
	return &application.Screen{IsPrimary: isPrimary, WorkArea: area}
}

// A placement mode that silently picks nothing leaves the island where it was,
// which the user reads as "the setting is broken". Each branch therefore has an
// answer even when the machine does not have the screen the mode names: no
// external display falls back to the primary one, and an empty screen list
// yields nil so the caller can report an honest failure instead of a frame.
func TestChooseScreenResolvesEveryMode(t *testing.T) {
	builtIn := screen(true, application.Rect{X: 0, Y: 0, Width: 1440, Height: 900})
	external := screen(false, application.Rect{X: 1440, Y: 0, Width: 1920, Height: 1080})
	screens := []*application.Screen{builtIn, external}

	if got := chooseScreen(screens, builtIn, "externalScreen", 0, 0); got != external {
		t.Fatal("externalScreen must pick the non-primary screen when one exists")
	}
	if got := chooseScreen(screens, builtIn, "builtInScreen", 1440, 0); got != builtIn {
		t.Fatal("builtInScreen must stick to the primary screen even when the point is elsewhere")
	}
	if got := chooseScreen(screens, builtIn, "mainScreen", 1440, 0); got != builtIn {
		t.Fatal("mainScreen is the same mode as builtInScreen")
	}
	if got := chooseScreen(screens, builtIn, "cursor", 1500, 500); got != external {
		t.Fatal("the default mode must follow the point onto the screen holding it")
	}
	if got := chooseScreen(screens, builtIn, "cursor", 0, 0); got != builtIn {
		t.Fatal("the default mode must follow the point back to the primary screen")
	}
}

func TestChooseScreenFallsBackInsteadOfReturningNothing(t *testing.T) {
	builtIn := screen(true, application.Rect{X: 0, Y: 0, Width: 1440, Height: 900})
	if got := chooseScreen([]*application.Screen{builtIn}, builtIn, "externalScreen", 0, 0); got != builtIn {
		t.Fatal("a machine with no external display must still place the island on the built-in one")
	}
	offscreen := screen(true, application.Rect{X: 0, Y: 0, Width: 100, Height: 100})
	if got := chooseScreen([]*application.Screen{offscreen}, offscreen, "cursor", 5000, 5000); got != offscreen {
		t.Fatal("a point outside every screen must fall back, not leave the island unplaced")
	}
	/* macOS reports no primary screen on some configurations; the first entry
	 * stands in so the island still has a home. */
	first := screen(false, application.Rect{X: 0, Y: 0, Width: 1280, Height: 800})
	if got := chooseScreen([]*application.Screen{first}, nil, "builtInScreen", 0, 0); got != first {
		t.Fatal("without a primary screen the first screen must stand in")
	}
	if got := chooseScreen(nil, nil, "cursor", 0, 0); got != nil {
		t.Fatal("an empty screen list must yield nil, not a fabricated area")
	}
}

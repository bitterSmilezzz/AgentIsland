package uiassets

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"agentisland.local/core/placement"
	"agentisland.local/core/settings"
)

// FrameControl is the native geometry surface the bridge may drive. Wails
// implements it; tests substitute a recorder so placement is verified without
// a GUI. Coordinates are logical points, the same units placement uses.
type FrameControl interface {
	Bounds() (placement.Frame, bool)
	SetFrame(placement.Frame) error
	WorkArea(mode string, x, y float64) (placement.Area, bool)
}

func numberArg(args map[string]json.RawMessage, name string) (float64, bool, error) {
	raw, ok := args[name]
	if !ok || string(raw) == "null" {
		return 0, false, nil
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, false, errors.New("invalid placement arguments")
	}
	return value, true, nil
}

func (a *API) placementArguments(request invokeRequest) (map[string]json.RawMessage, error) {
	var args map[string]json.RawMessage
	if err := json.Unmarshal(request.Args, &args); err != nil {
		return nil, errors.New("invalid placement arguments")
	}
	return args, nil
}

// saveSetting patches one settings key and returns the normalized result.
func (a *API) saveSetting(patch map[string]json.RawMessage) (settings.Settings, error) {
	store := settings.NewStore(a.SettingsDir)
	current := store.Load()
	next, err := current.Patch(patch)
	if err != nil {
		return settings.Settings{}, err
	}
	if err := store.Save(next); err != nil {
		return settings.Settings{}, err
	}
	return next, nil
}

// applyAndSavePlacement writes the preference only after the window accepts the
// frame. If saving fails, restore the old frame while this request still owns it.
func (a *API) applyAndSavePlacement(before, target placement.Frame, patch map[string]json.RawMessage) (settings.Settings, error) {
	if err := a.Frames.SetFrame(target); err != nil {
		return settings.Settings{}, err
	}
	applied, hasApplied := a.Frames.Bounds()
	next, err := a.saveSetting(patch)
	if err != nil && hasApplied && applied != before {
		if current, ok := a.Frames.Bounds(); ok && current == applied {
			if restoreErr := a.Frames.SetFrame(before); restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("restore window frame: %w", restoreErr))
			}
		}
	}
	return next, err
}

// SettingsSnapshot exposes the loaded settings for the sampler loop.
func (a *API) SettingsSnapshot() settings.Settings { return a.settingsSnapshot() }

func (a *API) settingsSnapshot() settings.Settings {
	if a.SettingsDir == "" {
		return settings.Default()
	}
	return settings.NewStore(a.SettingsDir).Load()
}

// workArea resolves the screen the window currently sits on. Without bounds
// the cursor is unavailable, so the primary screen is the honest fallback.
func (a *API) workArea(mode string) (placement.Area, error) {
	bounds, ok := a.Frames.Bounds()
	x, y := 0.0, 0.0
	if ok {
		x, y = bounds.X+bounds.W/2, bounds.Y+bounds.H/2
	}
	area, found := a.Frames.WorkArea(mode, x, y)
	if !found || !(area.W > 0 && area.H > 0) {
		return placement.Area{}, errors.New("work area is unavailable")
	}
	return area, nil
}

func (a *API) placeIsland(w http.ResponseWriter, request invokeRequest) {
	args, err := a.placementArguments(request)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	width, hasWidth, err := numberArg(args, "width")
	height, hasHeight, err2 := numberArg(args, "height")
	if err != nil || err2 != nil || !hasWidth || !hasHeight || width <= 0 || height <= 0 {
		writeError(w, http.StatusBadRequest, "invalid placement arguments")
		return
	}
	current := a.settingsSnapshot()
	area, err := a.workArea(current.ScreenFollowMode)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	x, y := placement.PlaceWith(placement.ParseEdge(current.DockEdge), current.DockAnchor, width, height, area)
	if err := a.Frames.SetFrame(placement.Frame{X: x, Y: y, W: width, H: height}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, nil)
}

func (a *API) placeSidebarFrame() error {
	current := a.settingsSnapshot()
	area, err := a.workArea(current.ScreenFollowMode)
	if err != nil {
		return err
	}
	frame := placement.SidebarFrame(placement.SidebarEdge(current.SidebarEdge), current.SidebarWidth, area)
	return a.Frames.SetFrame(frame)
}

func (a *API) placeSidebar(w http.ResponseWriter) {
	if err := a.placeSidebarFrame(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, nil)
}

func (a *API) setSidebarWidth(w http.ResponseWriter, request invokeRequest) {
	args, err := a.placementArguments(request)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	width, present, err := numberArg(args, "width")
	if err != nil || !present {
		writeError(w, http.StatusBadRequest, "invalid placement arguments")
		return
	}
	clamped := placement.ClampSidebarWidth(width)
	encoded, _ := json.Marshal(clamped)
	next, err := a.updateSidebarPlacement(map[string]json.RawMessage{"sidebar_width": encoded})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, next.SidebarWidth)
}

func (a *API) updateSidebarPlacement(patch map[string]json.RawMessage) (settings.Settings, error) {
	if a.Frames == nil || a.FrameShell != "sidebar" {
		return a.saveSetting(patch)
	}
	before, ok := a.Frames.Bounds()
	if !ok {
		return settings.Settings{}, errors.New("window bounds are unavailable")
	}
	next, err := a.settingsSnapshot().Patch(patch)
	if err != nil {
		return settings.Settings{}, err
	}
	area, err := a.workArea(next.ScreenFollowMode)
	if err != nil {
		return settings.Settings{}, err
	}
	target := placement.SidebarFrame(placement.SidebarEdge(next.SidebarEdge), next.SidebarWidth, area)
	return a.applyAndSavePlacement(before, target, patch)
}

func (a *API) setDockEdge(w http.ResponseWriter, request invokeRequest) {
	args, err := a.placementArguments(request)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var edge string
	if raw, ok := args["edge"]; ok {
		if err := json.Unmarshal(raw, &edge); err != nil {
			writeError(w, http.StatusBadRequest, "invalid placement arguments")
			return
		}
	}
	before, ok := a.Frames.Bounds()
	if !ok {
		writeError(w, http.StatusInternalServerError, "window bounds are unavailable")
		return
	}
	current := a.settingsSnapshot()
	area, err := a.workArea(current.ScreenFollowMode)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	edgeValue := placement.ParseEdge(edge)
	x, y := placement.PlaceWith(edgeValue, current.DockAnchor, before.W, before.H, area)
	target := placement.Frame{X: x, Y: y, W: before.W, H: before.H}
	encoded, _ := json.Marshal(string(edgeValue))
	if _, err := a.applyAndSavePlacement(before, target, map[string]json.RawMessage{"dock_edge": encoded}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, nil)
}

func (a *API) snapNearestEdge(w http.ResponseWriter, request invokeRequest) {
	args, err := a.placementArguments(request)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	width, hasWidth, err := numberArg(args, "width")
	height, hasHeight, err2 := numberArg(args, "height")
	if err != nil || err2 != nil || !hasWidth || !hasHeight || width <= 0 || height <= 0 {
		writeError(w, http.StatusBadRequest, "invalid placement arguments")
		return
	}
	bounds, ok := a.Frames.Bounds()
	if !ok {
		writeError(w, http.StatusInternalServerError, "window bounds are unavailable")
		return
	}
	centerX, centerY := bounds.X+bounds.W/2, bounds.Y+bounds.H/2
	area, err := a.workArea(a.settingsSnapshot().ScreenFollowMode)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	edge, anchor := placement.NearestEdge(centerX, centerY, area)
	encodedEdge, _ := json.Marshal(string(edge))
	encodedAnchor, _ := json.Marshal(anchor)
	x, y := placement.PlaceWith(edge, anchor, width, height, area)
	target := placement.Frame{X: x, Y: y, W: width, H: height}
	if _, err := a.applyAndSavePlacement(bounds, target, map[string]json.RawMessage{"dock_edge": encodedEdge, "dock_anchor": encodedAnchor}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, string(edge))
}

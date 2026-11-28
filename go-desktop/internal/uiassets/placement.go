package uiassets

import (
	"encoding/json"
	"errors"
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
func (a *API) workArea(mode string) placement.Area {
	bounds, ok := a.Frames.Bounds()
	x, y := 0.0, 0.0
	if ok {
		x, y = bounds.X+bounds.W/2, bounds.Y+bounds.H/2
	}
	area, found := a.Frames.WorkArea(mode, x, y)
	if !found {
		return placement.Area{}
	}
	return area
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
	area := a.workArea(current.ScreenFollowMode)
	x, y := placement.PlaceWith(placement.ParseEdge(current.DockEdge), current.DockAnchor, width, height, area)
	if err := a.Frames.SetFrame(placement.Frame{X: x, Y: y, W: width, H: height}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, nil)
}

func (a *API) placeSidebarFrame() error {
	current := a.settingsSnapshot()
	area := a.workArea(current.ScreenFollowMode)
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
	next, err := a.saveSetting(map[string]json.RawMessage{"sidebar_width": encoded})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.placeSidebarFrame(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, next.SidebarWidth)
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
	parsed := placement.ParseEdge(edge)
	encoded, _ := json.Marshal(string(parsed))
	if _, err := a.saveSetting(map[string]json.RawMessage{"dock_edge": encoded}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.repositionIsland(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, nil)
}

// repositionIsland re-applies the stored edge and anchor to the current size.
func (a *API) repositionIsland() error {
	bounds, ok := a.Frames.Bounds()
	if !ok {
		return errors.New("window bounds are unavailable")
	}
	current := a.settingsSnapshot()
	area := a.workArea(current.ScreenFollowMode)
	x, y := placement.PlaceWith(placement.ParseEdge(current.DockEdge), current.DockAnchor, bounds.W, bounds.H, area)
	return a.Frames.SetFrame(placement.Frame{X: x, Y: y, W: bounds.W, H: bounds.H})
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
	area := a.workArea(a.settingsSnapshot().ScreenFollowMode)
	edge, anchor := placement.NearestEdge(centerX, centerY, area)
	if area.W <= 0 || area.H <= 0 {
		writeError(w, http.StatusInternalServerError, "work area is unavailable")
		return
	}
	encodedEdge, _ := json.Marshal(string(edge))
	encodedAnchor, _ := json.Marshal(anchor)
	next, err := a.saveSetting(map[string]json.RawMessage{"dock_edge": encodedEdge, "dock_anchor": encodedAnchor})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	x, y := placement.PlaceWith(edge, next.DockAnchor, width, height, area)
	if err := a.Frames.SetFrame(placement.Frame{X: x, Y: y, W: width, H: height}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, string(edge))
}

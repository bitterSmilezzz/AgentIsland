package uiassets

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agentisland.local/core/placement"
	"agentisland.local/core/settings"
)

type fakeFrames struct {
	bounds          placement.Frame
	area            placement.Area
	frames          []placement.Frame
	areaUnavailable bool
	frameError      error
	afterSetFrame   func()
}

func (f *fakeFrames) Bounds() (placement.Frame, bool) { return f.bounds, true }

func (f *fakeFrames) SetFrame(frame placement.Frame) error {
	if f.frameError != nil {
		return f.frameError
	}
	f.frames = append(f.frames, frame)
	f.bounds = frame
	if f.afterSetFrame != nil {
		f.afterSetFrame()
	}
	return nil
}

func (f *fakeFrames) WorkArea(mode string, x, y float64) (placement.Area, bool) {
	return f.area, !f.areaUnavailable
}

func placementAPI(t *testing.T) (*API, *fakeFrames) {
	t.Helper()
	api := fixtureAPI(t, 0)
	api.SettingsDir = t.TempDir()
	frames := &fakeFrames{
		bounds: placement.Frame{X: 500, Y: 300, W: 330, H: 480},
		area:   placement.Area{X: 0, Y: 0, W: 1440, H: 900},
	}
	api.Frames = frames
	api.FrameShell = "sidebar"
	return api, frames
}

func placementCall(t *testing.T, api *API, command, args string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(`{"cmd":"`+command+`","args":`+args+`}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	return response
}

func TestPlaceIslandUsesTheStoredEdgeAndAnchor(t *testing.T) {
	api, frames := placementAPI(t)
	if response := placementCall(t, api, "place_island", `{"width":330,"height":480}`); response.Code != http.StatusOK {
		t.Fatalf("place_island: %d %s", response.Code, response.Body.String())
	}
	want := placement.Frame{X: 1440.0/2 - 165, Y: 0, W: 330, H: 480}
	if len(frames.frames) != 1 || frames.frames[0] != want {
		t.Fatalf("frames: %+v, want %+v", frames.frames, want)
	}
	// The stored anchor moves the window along the edge.
	response := placementCall(t, api, "snap_nearest_edge", `{"width":330,"height":480}`)
	if response.Code != http.StatusOK {
		t.Fatalf("snap: %d %s", response.Code, response.Body.String())
	}
	if got := strings.TrimSpace(response.Body.String()); got != `"top"` {
		t.Fatalf("snapped edge: %s", got)
	}
	store := settings.NewStore(api.SettingsDir)
	stored := store.Load()
	if stored.DockEdge != "top" || stored.DockAnchor < 0.49 || stored.DockAnchor > 0.51 {
		t.Fatalf("persisted dock state: %q %v", stored.DockEdge, stored.DockAnchor)
	}
	if frames.frames[len(frames.frames)-1] != (placement.Frame{X: 720 - 165, Y: 0, W: 330, H: 480}) {
		t.Fatalf("snapped frame: %+v", frames.frames[len(frames.frames)-1])
	}
}

func TestPlacementRejectsBadArgumentsAndMissingGeometry(t *testing.T) {
	api, _ := placementAPI(t)
	for _, test := range []struct{ command, args string }{
		{"place_island", `{"width":0,"height":480}`},
		{"place_island", `{"width":"330","height":480}`},
		{"snap_nearest_edge", `{}`},
		{"set_sidebar_width", `{"width":"wide"}`},
	} {
		if response := placementCall(t, api, test.command, test.args); response.Code != http.StatusBadRequest {
			t.Fatalf("%s %s: %d %s", test.command, test.args, response.Code, response.Body.String())
		}
	}
	api.Frames = nil
	if response := placementCall(t, api, "place_island", `{"width":330,"height":480}`); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing geometry: %d", response.Code)
	}
}

func TestPlacementDoesNotWriteAFrameWithoutAWorkArea(t *testing.T) {
	cases := []struct{ command, args string }{
		{"place_island", "{\"width\":88,\"height\":17}"},
		{"place_sidebar", "{}"},
		{"set_dock_edge", "{\"edge\":\"right\"}"},
		{"set_sidebar_width", "{\"width\":300}"},
		{"set_sidebar_edge", "{\"edge\":\"left\"}"},
		{"snap_nearest_edge", "{\"width\":88,\"height\":17}"},
	}
	for _, test := range cases {
		t.Run(test.command, func(t *testing.T) {
			for _, state := range []string{"missing", "empty"} {
				t.Run(state, func(t *testing.T) {
					api, frames := placementAPI(t)
					if err := settings.NewStore(api.SettingsDir).Save(settings.Default()); err != nil {
						t.Fatal(err)
					}
					path := filepath.Join(api.SettingsDir, "settings.json")
					original, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					if state == "missing" {
						frames.areaUnavailable = true
					} else {
						frames.area.H = 0
					}
					response := placementCall(t, api, test.command, test.args)
					if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "work area is unavailable") {
						t.Fatalf("unavailable work area must be reported: %d %s", response.Code, response.Body.String())
					}
					if len(frames.frames) != 0 {
						t.Fatalf("unavailable work area changed the native frame: %+v", frames.frames)
					}
					after, err := os.ReadFile(path)
					if err != nil || string(after) != string(original) {
						t.Fatalf("unavailable work area changed persisted settings: %v", err)
					}
				})
			}
		})
	}
}

func TestPlacementSettingsPreserveStateOnEitherWriteFailure(t *testing.T) {
	t.Run("window refused the frame", func(t *testing.T) {
		api, frames := placementAPI(t)
		frames.frameError = errors.New("window refused frame")
		response := placementCall(t, api, "set_sidebar_edge", "{\"edge\":\"left\"}")
		if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "window refused frame") {
			t.Fatalf("native failure was not reported: %d %s", response.Code, response.Body.String())
		}
		if _, err := os.Stat(filepath.Join(api.SettingsDir, "settings.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the failed frame published settings: %v", err)
		}
	})
	t.Run("disk rejected settings publication", func(t *testing.T) {
		api, frames := placementAPI(t)
		before := frames.bounds
		path := filepath.Join(api.SettingsDir, "settings.json")
		frames.afterSetFrame = func() {
			frames.afterSetFrame = nil
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		response := placementCall(t, api, "set_dock_edge", "{\"edge\":\"right\"}")
		if response.Code != http.StatusInternalServerError {
			t.Fatalf("settings failure was not reported: %d %s", response.Code, response.Body.String())
		}
		if len(frames.frames) != 2 || frames.frames[0] == before || frames.bounds != before {
			t.Fatalf("settings failure did not restore the previous frame: %+v", frames.frames)
		}
	})
}

func TestSidebarPreferenceDoesNotMoveADifferentShell(t *testing.T) {
	for _, shell := range []string{"workbench", "island"} {
		t.Run(shell, func(t *testing.T) {
			api, frames := placementAPI(t)
			api.FrameShell = shell
			response := placementCall(t, api, "set_sidebar_edge", "{\"edge\":\"left\"}")
			if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "\"left\"" {
				t.Fatalf("side preference was not saved: %d %s", response.Code, response.Body.String())
			}
			if got := settings.NewStore(api.SettingsDir).Load().SidebarEdge; got != "left" || len(frames.frames) != 0 {
				t.Fatalf("side preference = %s; frames applied to %s: %+v", got, shell, frames.frames)
			}
		})
	}
}

func TestSidebarPlacementSpansTheWorkAreaAndClampsWidth(t *testing.T) {
	api, frames := placementAPI(t)
	for _, test := range []struct {
		request, want, x float64
	}{
		{10, placement.MinSidebarWidth, 1440 - placement.MinSidebarWidth},
		{5000, placement.MaxSidebarWidth, 1440 - placement.MaxSidebarWidth},
		{300, 300, 1140},
	} {
		body := `{"width":` + strconv.FormatFloat(test.request, 'f', -1, 64) + `}`
		if response := placementCall(t, api, "set_sidebar_width", body); response.Code != http.StatusOK {
			t.Fatalf("set width %v: %d %s", test.request, response.Code, response.Body.String())
		}
		last := frames.frames[len(frames.frames)-1]
		if last.W != test.want || last.X != test.x || last.H != 900 {
			t.Fatalf("width %v frame: %+v", test.request, last)
		}
	}
	if response := placementCall(t, api, "set_sidebar_edge", `{"edge":"left","mode":""}`); response.Code != http.StatusOK {
		t.Fatalf("edge: %d %s", response.Code, response.Body.String())
	}
	last := frames.frames[len(frames.frames)-1]
	if last.X != 0 || last.W != 300 {
		t.Fatalf("left sidebar frame: %+v", last)
	}
	api.SettingsDir = filepath.Join(t.TempDir(), "missing")
	if response := placementCall(t, api, "place_sidebar", `{}`); response.Code != http.StatusOK {
		t.Fatalf("defaults must still place: %d %s", response.Code, response.Body.String())
	}
}

func TestRepositionAfterDockEdgeChangeKeepsTheWindowSize(t *testing.T) {
	api, frames := placementAPI(t)
	response := placementCall(t, api, "set_dock_edge", `{"edge":"left"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("set_dock_edge: %d %s", response.Code, response.Body.String())
	}
	last := frames.frames[len(frames.frames)-1]
	if last.X != 0 || last.W != 330 || last.H != 480 || math.Abs(last.Y-(900/2-240)) > 1e-9 {
		t.Fatalf("left dock frame: %+v", last)
	}
	response = placementCall(t, api, "set_dock_edge", `{"edge":"nonsense"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("unknown edge: %d", response.Code)
	}
	if strings.TrimSpace(response.Body.String()) != "null" || settings.NewStore(api.SettingsDir).Load().DockEdge != "top" {
		t.Fatalf("unknown edge must fall back to top")
	}
}

// numberArg is the only place a placement argument becomes a number. A JSON
// null must read as "not supplied" rather than as the value zero: writing zero
// would silently move the window to the screen origin.
func TestNumberArgTreatsNullAsNotSupplied(t *testing.T) {
	args := map[string]json.RawMessage{
		"null":  json.RawMessage("null"),
		"value": json.RawMessage("42.5"),
		"zero":  json.RawMessage("0"),
		"text":  json.RawMessage(`"nope"`),
	}
	for _, name := range []string{"absent", "null"} {
		value, present, err := numberArg(args, name)
		if err != nil || present || value != 0 {
			t.Errorf("%s: must read as not supplied, got %v %v %v", name, value, present, err)
		}
	}
	value, present, err := numberArg(args, "value")
	if err != nil || !present || value != 42.5 {
		t.Errorf("value: %v %v %v", value, present, err)
	}
	value, present, err = numberArg(args, "zero")
	if err != nil || !present || value != 0 {
		t.Errorf("zero is a supplied value, not an absence: %v %v %v", value, present, err)
	}
	if _, _, err := numberArg(args, "text"); err == nil {
		t.Error("a non-number must be refused")
	}
}

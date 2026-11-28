package uiassets

import (
	"net/http"
	"sync/atomic"
	"testing"
)

type fakeMotionWindow struct {
	visible bool
}

func (f fakeMotionWindow) Frame() (float64, float64, float64, float64, bool) {
	return 100, 40, 420, 320, f.visible
}

func TestMotionProbeCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	disabled := layoutCall(api, "motion_probe_frame", "{}")
	if disabled.Code != http.StatusBadRequest || !containsString(disabled.Body.String(), "not enabled") {
		t.Fatalf("disabled: %d %s", disabled.Code, disabled.Body.String())
	}
	started := &atomic.Bool{}
	finish := make(chan bool, 1)
	api.MotionEnabled = true
	api.MotionStarted = started
	api.MotionWindow = fakeMotionWindow{visible: true}
	api.MotionFinish = func(passed bool) { finish <- passed }
	frame := layoutCall(api, "motion_probe_frame", "{}")
	if frame.Code != http.StatusOK || !containsString(frame.Body.String(), "\"width\":420") || !containsString(frame.Body.String(), "\"visible\":true") {
		t.Fatalf("frame: %d %s", frame.Code, frame.Body.String())
	}
	if !started.Load() {
		t.Fatal("probe start not recorded")
	}
	done := layoutCall(api, "motion_probe_finish", `{"passed":true}`)
	if done.Code != http.StatusOK {
		t.Fatalf("finish: %d %s", done.Code, done.Body.String())
	}
	if passed := <-finish; !passed {
		t.Fatal("finish result not forwarded")
	}
}

func containsString(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

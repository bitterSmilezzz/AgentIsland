package uiassets

import (
	"encoding/json"
	"net/http"
)

// MotionWindow is the native frame the explicit motion probe reports.
type MotionWindow interface {
	Frame() (x, y, width, height float64, visible bool)
}

func (a *API) motionProbeFrame(w http.ResponseWriter) {
	if !a.MotionEnabled {
		writeError(w, http.StatusBadRequest, "Native motion probe is not enabled")
		return
	}
	if a.MotionStarted != nil {
		a.MotionStarted.Store(true)
	}
	if a.MotionWindow == nil {
		writeError(w, http.StatusBadRequest, "Missing native window")
		return
	}
	x, y, width, height, visible := a.MotionWindow.Frame()
	writeJSON(w, map[string]any{"x": x, "y": y, "width": width, "height": height, "visible": visible})
}

func (a *API) motionProbeFinish(w http.ResponseWriter, body json.RawMessage) {
	if !a.MotionEnabled {
		writeError(w, http.StatusBadRequest, "Native motion probe is not enabled")
		return
	}
	var request struct {
		Passed bool `json:"passed"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if a.MotionFinish != nil {
		go a.MotionFinish(request.Passed)
	}
	writeJSON(w, map[string]any{"ok": true})
}

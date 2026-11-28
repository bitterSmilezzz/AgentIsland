package uiassets

import (
	"net/http"
)

// LayoutCapabilities is what the native window-inspection surface can do.
// Permission is reported honestly: the UI hides the window list when access
// is denied instead of showing an empty list as if no tools were running.
type LayoutCapabilities struct {
	Supported         bool    `json:"supported"`
	PermissionGranted bool    `json:"permission_granted"`
	Reason            *string `json:"reason"`
}

// LayoutAccess is the native permission surface for window arrangement.
type LayoutAccess interface {
	Capabilities() LayoutCapabilities
	OpenPermissions() error
}

func (a *API) layoutCapabilities(w http.ResponseWriter) {
	if a.LayoutAccess == nil {
		writeError(w, http.StatusServiceUnavailable, "window layout is unavailable in this build")
		return
	}
	writeJSON(w, a.LayoutAccess.Capabilities())
}

func (a *API) layoutOpenPermissions(w http.ResponseWriter) {
	if a.LayoutAccess == nil {
		writeError(w, http.StatusServiceUnavailable, "window layout is unavailable in this build")
		return
	}
	if err := a.LayoutAccess.OpenPermissions(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, nil)
}

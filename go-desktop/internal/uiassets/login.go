package uiassets

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// LoginControl is the native login-item surface. It reports the actual
// registration after every change: a refused system call must be visible to
// the user rather than silently reported as success.
type LoginControl interface {
	IsEnabled() bool
	Set(enabled bool) error
}

func (a *API) setLoginAtLogin(w http.ResponseWriter, request invokeRequest) {
	if a.Login == nil {
		writeError(w, http.StatusServiceUnavailable, "login items are unavailable in this build")
		return
	}
	var arguments struct {
		Enabled *bool `json:"enabled"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(request.Args)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&arguments); err != nil || arguments.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid login item arguments")
		return
	}
	if err := a.Login.Set(*arguments.Enabled); err != nil && a.Logf != nil {
		a.Logf("[launchAtLogin] 失败: " + err.Error())
	}
	// Read back, never echo the request: the system may have refused it.
	writeJSON(w, a.Login.IsEnabled())
}

func (a *API) loginAtLoginState(w http.ResponseWriter) {
	if a.Login == nil {
		writeError(w, http.StatusServiceUnavailable, "login items are unavailable in this build")
		return
	}
	writeJSON(w, a.Login.IsEnabled())
}

var errLoginUnavailable = errors.New("login item control is unavailable")

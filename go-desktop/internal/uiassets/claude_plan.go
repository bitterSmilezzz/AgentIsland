package uiassets

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"

	"agentisland.local/core/plan"
)

// claudePlanRuntime builds the runtime lazily so a shell that never opens the
// plan page never touches ~/.claude.
func (a *API) claudePlanRuntime() (*plan.Runtime, error) {
	a.claudeMu.Lock()
	defer a.claudeMu.Unlock()
	if a.claudeRuntime != nil {
		return a.claudeRuntime, nil
	}
	home := a.ClaudeHome
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil, errors.New("missing")
		}
		home = filepath.Join(userHome, ".claude")
	}
	records := filepath.Join(a.SettingsDir, "claude-plan-hooks")
	if a.SettingsDir == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil, errors.New("missing")
		}
		records = filepath.Join(userHome, "Library", "Application Support", "AgentIsland", "claude-plan-hooks")
	}
	binary, err := os.Executable()
	if err != nil {
		return nil, errors.New("invalid")
	}
	trash := ""
	if userHome, err := os.UserHomeDir(); err == nil {
		trash = filepath.Join(userHome, ".Trash")
	}
	config := plan.NewConfigStoreWithTrash(home, records, binary, trash)
	runtime := plan.NewRuntime(config, plan.DefaultReceiverRoot(), []string{filepath.Join(home, "projects"), filepath.Join(home, "sessions")})
	a.claudeRuntime = runtime
	return runtime, nil
}

func (a *API) claudePlanStatus(w http.ResponseWriter) {
	runtime, err := a.claudePlanRuntime()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, runtime.Status())
}

func (a *API) claudePlanResume(w http.ResponseWriter, args json.RawMessage) {
	var input struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		writeError(w, http.StatusBadRequest, "changed")
		return
	}
	runtime, err := a.claudePlanRuntime()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err := runtime.Resume(input.Revision); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, runtime.Status())
}

func (a *API) claudePlanPause(w http.ResponseWriter) {
	runtime, err := a.claudePlanRuntime()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err := runtime.Pause(); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, runtime.Status())
}

func (a *API) claudePlanPreview(w http.ResponseWriter, args json.RawMessage) {
	var input struct {
		Action   string `json:"action"`
		Revision string `json:"revision"`
		BackupID string `json:"backupId"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid")
		return
	}
	runtime, err := a.claudePlanRuntime()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	config := runtime.Config()
	var preview plan.Preview
	switch plan.Action(input.Action) {
	case plan.ActionEnable, plan.ActionDisable:
		preview, err = config.Preview(plan.Action(input.Action), input.Revision)
	case plan.ActionRestore:
		preview, err = config.PreviewRestore(input.Revision, input.BackupID)
	case plan.ActionTrashBackup:
		preview, err = config.PreviewTrash(input.Revision, input.BackupID)
	default:
		err = errors.New("invalid")
	}
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, preview)
}

func (a *API) claudePlanApply(w http.ResponseWriter, args json.RawMessage) {
	var input struct {
		PlanID string `json:"planId"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid")
		return
	}
	runtime, err := a.claudePlanRuntime()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	applied, err := runtime.Config().Apply(input.PlanID)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, applied)
}

func (a *API) claudePlanCancel(w http.ResponseWriter) {
	runtime, err := a.claudePlanRuntime()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	runtime.Config().Cancel()
	writeJSON(w, map[string]bool{"cancelled": true})
}

// ClaudePlanRuntimeForSampler exposes only the capture cache to the sampler.
func (a *API) ClaudePlanRuntimeForSampler() (*plan.Runtime, error) {
	return a.claudePlanRuntime()
}

package uiassets

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"agentisland.local/core/projectauth"
	"agentisland.local/core/tasks"
)

const projectAuthChangedEvent = "managed-run-authorization://changed"

// Serialize the task board's project deletion with local consent mutations.
var projectAuthMu sync.Mutex

func (a *API) deleteTaskProject(store tasks.WriteStore, projectID string, revision uint64) (tasks.Data, error) {
	projectAuthMu.Lock()
	defer projectAuthMu.Unlock()
	if a.ProjectAuth != nil {
		if err := a.requireAuthorizationProject(projectID); err != nil {
			return tasks.Data{}, authorizationError(err)
		}
		enabled, err := a.ProjectAuth.HasEnabledGrant(projectID)
		if err != nil {
			return tasks.Data{}, authorizationError(err)
		}
		if enabled {
			return tasks.Data{}, tasks.Error{Code: "project_authorized", Message: "该项目仍有运行授权，请先撤销授权后再删除。"}
		}
	}
	return store.ProjectDelete(projectID, revision)
}

var authMessages = map[error]string{
	projectauth.ErrInvalidProject:    "项目标识无效。",
	projectauth.ErrInvalidRoles:      "请选择有效且互不重复的角色。",
	projectauth.ErrUnknownProject:    "项目不存在。",
	projectauth.ErrChanged:           "授权策略已更新，请重新核对。",
	projectauth.ErrConsentMissing:    "目录确认已失效，请重新选择。",
	projectauth.ErrConsentExpired:    "目录确认已过期，请重新选择。",
	projectauth.ErrConsentMismatch:   "目录确认与当前项目或策略不匹配。",
	projectauth.ErrAnchorUnavailable: "系统钥匙串不可用，授权保持关闭。",
	projectauth.ErrAnchorMissing:     "缺少可信授权锚，请逐项目重新确认。",
	projectauth.ErrAnchorMismatch:    "策略与系统钥匙串不匹配，授权保持关闭。",
	projectauth.ErrAnchorRecovery:    "授权恢复记录无法核实。",
	projectauth.ErrRootChanged:       "项目目录身份已变化，请重新选择。",
	projectauth.ErrRootMissing:       "项目目录不存在。",
	projectauth.ErrRootUnavailable:   "无法读取本机项目目录。",
}

func authorizationError(err error) tasks.Error {
	var taskErr tasks.Error
	if errors.As(err, &taskErr) {
		return taskErr
	}
	message := authMessages[err]
	if message == "" {
		message = "无法核实项目授权，请重新读取。"
	}
	return tasks.Error{Code: err.Error(), Message: message}
}

func writeAuthError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusConflict)
	_ = json.NewEncoder(w).Encode(authorizationError(err))
}

func (a *API) requireAuthorizationProject(projectID string) error {
	if a.TasksPath == "" {
		return tasks.Error{Code: "unavailable", Message: "任务服务暂不可用。"}
	}
	data, err := (tasks.Store{Path: a.TasksPath}).Load()
	if err != nil {
		return err
	}
	for _, project := range data.Projects {
		if project.ID == projectID {
			return nil
		}
	}
	return projectauth.ErrUnknownProject
}

type projectAuthorizationArgs struct {
	ProjectID              string             `json:"projectId"`
	ExpectedPolicyRevision *uint64            `json:"expectedPolicyRevision"`
	CandidateToken         string             `json:"candidateToken"`
	Roles                  []projectauth.Role `json:"roles"`
	HistoryCaptureEnabled  *bool              `json:"historyCaptureEnabled"`
	Enabled                *bool              `json:"enabled"`
	Token                  string             `json:"token"`
}

func (a *API) projectAuthorization(w http.ResponseWriter, request invokeRequest) {
	if a.ProjectAuth == nil {
		writeAuthError(w, projectauth.ErrAnchorUnavailable)
		return
	}
	var args projectAuthorizationArgs
	if json.Unmarshal(request.Args, &args) != nil {
		writeAuthError(w, tasks.Error{Code: "invalid_input", Message: "项目授权参数无效。"})
		return
	}
	if request.Cmd == "task_project_authorization_cancel_consent" {
		a.ProjectAuth.Cancel(args.Token)
		writeJSON(w, nil)
		return
	}
	if request.Cmd == "task_project_authorization_choose_root" {
		a.projectAuthChooseRoot(w, args)
		return
	}
	view, changed, err := a.projectAuthUpdate(request.Cmd, args)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	writeJSON(w, view)
	if changed {
		a.Events.broadcast(projectAuthChangedEvent, args.ProjectID)
	}
}

func (a *API) projectAuthChooseRoot(w http.ResponseWriter, args projectAuthorizationArgs) {
	if args.ExpectedPolicyRevision == nil {
		writeAuthError(w, projectauth.ErrChanged)
		return
	}
	before, _, err := a.projectAuthUpdate("task_project_authorization_snapshot", args)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	if !before.PolicyAnchorSupported {
		writeAuthError(w, projectauth.ErrAnchorUnavailable)
		return
	}
	if before.PolicyRevision != *args.ExpectedPolicyRevision {
		writeAuthError(w, projectauth.ErrChanged)
		return
	}
	if a.ProjectPicker == nil {
		writeAuthError(w, projectauth.ErrRootUnavailable)
		return
	}
	path, chosen, err := a.ProjectPicker.PickDirectory("选择此项目对应的本机目录", "选择目录后可核对授权范围。")
	if err != nil {
		writeAuthError(w, projectauth.ErrRootUnavailable)
		return
	}
	if !chosen {
		writeJSON(w, nil)
		return
	}
	candidate, err := a.prepareProjectConsent(args, path)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	writeJSON(w, candidate)
}

func (a *API) prepareProjectConsent(args projectAuthorizationArgs, path string) (projectauth.Candidate, error) {
	projectAuthMu.Lock()
	defer projectAuthMu.Unlock()
	if err := a.requireAuthorizationProject(args.ProjectID); err != nil {
		return projectauth.Candidate{}, err
	}
	return a.ProjectAuth.Prepare(args.ProjectID, path, *args.ExpectedPolicyRevision)
}

func (a *API) projectAuthUpdate(command string, args projectAuthorizationArgs) (projectauth.View, bool, error) {
	projectAuthMu.Lock()
	defer projectAuthMu.Unlock()
	if err := a.requireAuthorizationProject(args.ProjectID); err != nil {
		return projectauth.View{}, false, err
	}
	if command == "task_project_authorization_snapshot" {
		view, err := a.ProjectAuth.View(args.ProjectID)
		return view, false, err
	}
	if args.ExpectedPolicyRevision == nil {
		return projectauth.View{}, false, projectauth.ErrChanged
	}
	revision := *args.ExpectedPolicyRevision
	var err error
	switch command {
	case "task_project_authorization_confirm":
		if args.HistoryCaptureEnabled == nil {
			return projectauth.View{}, false, tasks.Error{Code: "invalid_input", Message: "请选择历史采集设置。"}
		}
		_, err = a.ProjectAuth.Confirm(args.ProjectID, args.CandidateToken, args.Roles, *args.HistoryCaptureEnabled, revision)
	case "task_project_authorization_revoke":
		_, err = a.ProjectAuth.Revoke(args.ProjectID, revision)
	case "task_project_authorization_set_history":
		if args.Enabled == nil {
			return projectauth.View{}, false, tasks.Error{Code: "invalid_input", Message: "请选择历史采集设置。"}
		}
		_, err = a.ProjectAuth.SetHistory(args.ProjectID, *args.Enabled, revision)
	}
	if err != nil {
		return projectauth.View{}, false, err
	}
	view, err := a.ProjectAuth.View(args.ProjectID)
	return view, true, err
}

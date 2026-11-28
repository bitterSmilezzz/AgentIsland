package uiassets

import (
	"encoding/json"
	"net/http"

	"agentisland.local/core/agents"
	"agentisland.local/core/sessioncatalog"
)

func (a *API) openAgentSession(w http.ResponseWriter, body json.RawMessage) {
	var request struct {
		Agent       string  `json:"agent"`
		Event       *string `json:"event"`
		ExpectedURL *string `json:"expectedUrl"`
	}
	if err := json.Unmarshal(body, &request); err != nil || request.Agent == "" {
		writeError(w, http.StatusBadRequest, "invalid session arguments")
		return
	}
	if a.LaunchSession == nil {
		writeError(w, http.StatusServiceUnavailable, "当前构建未接入工具会话跳转")
		return
	}
	if request.Event != nil {
		target := a.eventSessionTarget(w, request.Agent, *request.Event)
		if target != nil {
			a.openSessionTarget(w, *target, request.ExpectedURL)
		}
		return
	}
	catalog := a.sessionCatalog.Read(sessioncatalog.Roots(a.CodexHome, a.AgentHome))
	var chosen *agents.Target
	var latest *agents.Target
	var latestModified *int64
	for index := range catalog.Items {
		item := catalog.Items[index]
		if item.Source.AgentID != request.Agent {
			continue
		}
		if item.ModifiedMS != nil && (latestModified == nil || *item.ModifiedMS > *latestModified) {
			latestModified = item.ModifiedMS
			target := item.Target
			latest = &target
		}
		if request.ExpectedURL != nil && item.Target.URL != nil && *item.Target.URL == *request.ExpectedURL {
			target := item.Target
			chosen = &target
			break
		}
	}
	if chosen == nil && request.ExpectedURL != nil {
		writeError(w, http.StatusBadRequest, "对应会话已更新，请重新点击")
		return
	}
	if chosen == nil {
		chosen = latest
	}
	if chosen == nil {
		writeError(w, http.StatusBadRequest, "该工具没有可跳转的会话")
		return
	}
	a.openSessionTarget(w, *chosen, request.ExpectedURL)
}

func (a *API) eventSessionTarget(w http.ResponseWriter, agentID, eventID string) *agents.Target {
	profile, ok := agents.Find(agentID)
	if !ok {
		writeError(w, http.StatusBadRequest, "未找到智能体")
		return nil
	}
	if a.TaskEvents == nil {
		writeError(w, http.StatusBadRequest, "这条提醒已更新，请重试")
		return nil
	}
	event, ok := a.TaskEvents.Find(eventID)
	if !ok || event.AgentID != agentID {
		writeError(w, http.StatusBadRequest, "这条提醒已更新，请重试")
		return nil
	}
	target := event.Target
	if target == nil {
		target = agents.Resolve(profile, nil)
	}
	if target == nil {
		writeError(w, http.StatusBadRequest, "此智能体尚未接入桌面工具跳转")
	}
	return target
}

func (a *API) openSessionTarget(w http.ResponseWriter, target agents.Target, expectedURL *string) {
	if expectedURL != nil && (target.URL == nil || *target.URL != *expectedURL) {
		writeError(w, http.StatusBadRequest, "对应会话已更新，请重新点击")
		return
	}
	if err := a.LaunchSession(target); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, target)
}

package uiassets

import (
	"encoding/json"
	"net/http"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/layout"
	"agentisland.local/core/layoutstore"
)

type LayoutProbe struct {
	Displays []layout.DisplayArea
	Windows  []layout.WindowCandidate
	Warnings []string
	Handles  map[string]layout.Handle
}

func (a *API) layoutCandidates(w http.ResponseWriter) {
	if a.Layout == nil || a.LayoutEnumerate == nil {
		writeError(w, http.StatusServiceUnavailable, "当前构建未接入窗口枚举")
		return
	}
	probe, err := a.LayoutEnumerate()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snapshot, err := a.Layout.ReplaceWithHandles(probe.Displays, probe.Windows, probe.Handles, probe.Warnings, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, snapshot)
}

func (a *API) layoutRecoveryPreview(w http.ResponseWriter, body json.RawMessage) {
	if a.Layout == nil || a.LayoutJournalPath == "" {
		writeError(w, http.StatusServiceUnavailable, "窗口操作不可用")
		return
	}
	if a.LayoutAccess == nil || !a.LayoutAccess.Capabilities().PermissionGranted {
		writeError(w, http.StatusBadRequest, "辅助功能权限不可用")
		return
	}
	var request struct {
		RecordID         string `json:"recordId"`
		SlotID           string `json:"slotId"`
		WindowID         string `json:"windowId"`
		HistoryRevision  string `json:"historyRevision"`
		ExpectedRevision uint64 `json:"expectedRevision"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	journal := layoutstore.NewJournalStore(a.LayoutJournalPath)
	now := time.Now()
	preview, err := a.Layout.PreviewRecovery(&journal, request.RecordID, request.SlotID, request.WindowID, request.HistoryRevision, request.ExpectedRevision, uint64(now.UnixMilli()), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, preview)
}

func (a *API) layoutApply(w http.ResponseWriter, body json.RawMessage) {
	if a.Layout == nil || a.LayoutEnumerate == nil || a.LayoutJournalPath == "" {
		writeError(w, http.StatusServiceUnavailable, "窗口操作不可用")
		return
	}
	if a.LayoutAccess == nil || !a.LayoutAccess.Capabilities().PermissionGranted {
		writeError(w, http.StatusBadRequest, "辅助功能权限不可用")
		return
	}
	var request struct {
		PreviewID        string `json:"previewId"`
		ExpectedRevision uint64 `json:"expectedRevision"`
		Context          *struct {
			ID                    string `json:"id"`
			ExpectedRevision      uint64 `json:"expectedRevision"`
			LayoutID              string `json:"layoutId"`
			ExpectedRulesRevision uint64 `json:"expectedRulesRevision"`
		} `json:"context"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	probe, err := a.LayoutEnumerate()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now()
	journal := layoutstore.NewJournalStore(a.LayoutJournalPath)
	var workspace *layoutstore.WorkspaceContext
	if request.Context != nil {
		workspace = &layoutstore.WorkspaceContext{
			ID: request.Context.ID, ExpectedRevision: request.Context.ExpectedRevision,
			LayoutID: request.Context.LayoutID, ExpectedRulesRevision: request.Context.ExpectedRulesRevision,
		}
	}
	result, err := a.Layout.Apply(request.PreviewID, request.ExpectedRevision, probe.Displays, &journal, nil, workspace, uint64(now.UnixMilli()), now)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, result)
}

func (a *API) layoutUndo(w http.ResponseWriter, body json.RawMessage) {
	if a.Layout == nil || a.LayoutEnumerate == nil {
		writeError(w, http.StatusServiceUnavailable, "窗口操作不可用")
		return
	}
	if a.LayoutAccess == nil || !a.LayoutAccess.Capabilities().PermissionGranted {
		writeError(w, http.StatusBadRequest, "辅助功能权限不可用")
		return
	}
	var request struct {
		OperationID string   `json:"operationId"`
		ForceIDs    []string `json:"forceIds"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	probe, err := a.LayoutEnumerate()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := a.Layout.Undo(request.OperationID, request.ForceIDs, probe.Displays)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, result)
}

func (a *API) layoutResolveRule(w http.ResponseWriter, body json.RawMessage) {
	if a.Layout == nil || a.LayoutRulesPath == "" {
		writeError(w, http.StatusServiceUnavailable, "布局规则不可用")
		return
	}
	var request struct {
		ID                    string `json:"id"`
		ExpectedRulesRevision uint64 `json:"expectedRulesRevision"`
		ExpectedRevision      uint64 `json:"expectedRevision"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rules := layoutstore.NewRulesStoreForTools(a.LayoutRulesPath, agents.KnownTool)
	rule, err := rules.Get(request.ID, request.ExpectedRulesRevision)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	selection, reason, err := a.Layout.ResolveRule(rule.Tools, nil, nil, request.ExpectedRevision, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]any{"rule": rule, "selection": selection, "needs_selection": reason != nil, "reason": reason})
}

func (a *API) layoutSaveRule(w http.ResponseWriter, body json.RawMessage) {
	if a.Layout == nil || a.LayoutRulesPath == "" {
		writeError(w, http.StatusServiceUnavailable, "布局规则不可用")
		return
	}
	var request struct {
		Name                  string   `json:"name"`
		Selection             []string `json:"selection"`
		ScreenID              string   `json:"screenId"`
		Template              string   `json:"template"`
		Gap                   float64  `json:"gap"`
		ExpectedRevision      uint64   `json:"expectedRevision"`
		ExpectedRulesRevision uint64   `json:"expectedRulesRevision"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tools, preference, err := a.Layout.RuleSelection(request.Selection, request.ScreenID, request.ExpectedRevision, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	rules := layoutstore.NewRulesStoreForTools(a.LayoutRulesPath, agents.KnownTool)
	list, err := rules.Save(request.Name, tools, layoutstore.Template(request.Template), request.Gap, layoutstore.ScreenPreference(preference), request.ExpectedRulesRevision)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, list)
}

func (a *API) layoutPreview(w http.ResponseWriter, body json.RawMessage) {
	if a.Layout == nil {
		writeError(w, http.StatusServiceUnavailable, "当前构建未接入窗口排列")
		return
	}
	if a.LayoutAccess == nil || !a.LayoutAccess.Capabilities().PermissionGranted {
		writeError(w, http.StatusBadRequest, "辅助功能权限不可用，请重新检查权限")
		return
	}
	var request struct {
		Selection        []string `json:"selection"`
		ScreenID         string   `json:"screenId"`
		Template         string   `json:"template"`
		Gap              float64  `json:"gap"`
		ExpectedRevision uint64   `json:"expectedRevision"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now().UnixMilli()
	if now < 0 {
		writeError(w, http.StatusBadRequest, "系统时间无效")
		return
	}
	preview, err := a.Layout.Preview(request.Selection, request.ScreenID, layout.Template(request.Template), request.Gap, request.ExpectedRevision, uint64(now), time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, preview)
}

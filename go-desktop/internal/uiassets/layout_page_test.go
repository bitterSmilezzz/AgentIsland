package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/layout"
	"agentisland.local/core/layoutstore"
)

type grantedAccess struct{ granted bool }

func (g grantedAccess) Capabilities() LayoutCapabilities {
	return LayoutCapabilities{Supported: true, PermissionGranted: g.granted}
}

func (g grantedAccess) OpenPermissions() error { return nil }

func layoutCall(api *API, command, args string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	return response
}

func (h *pageFakeHandle) InspectCandidate() layout.WindowCandidate {
	value, _ := h.Inspect()
	return value
}

func TestLayoutCandidatesAndPreviewCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.Layout = layout.NewStore()
	api.LayoutAccess = grantedAccess{granted: true}
	display := layout.DisplayArea{ScreenID: "screen", Rect: layout.Rect{X: 0, Y: 24, Width: 1440, Height: 900}, Scale: 2}
	window := layout.WindowCandidate{WindowID: "id0", AgentID: "codex", Application: "Codex", Title: "main", Rect: layout.Rect{X: 40, Y: 40, Width: 600, Height: 400}, Movable: true, Resizable: true}
	api.LayoutEnumerate = func() (LayoutProbe, error) {
		return LayoutProbe{Displays: []layout.DisplayArea{display}, Windows: []layout.WindowCandidate{window}, Warnings: []string{"部分窗口未读取"}}, nil
	}
	candidates := layoutCall(api, "window_layout_candidates", "{}")
	if candidates.Code != http.StatusOK || !strings.Contains(candidates.Body.String(), "\"revision\":1") || !strings.Contains(candidates.Body.String(), "\"screen_id\":\"screen\"") {
		t.Fatalf("candidates: %d %s", candidates.Code, candidates.Body.String())
	}
	preview := layoutCall(api, "window_layout_preview", `{"selection":["id0"],"screenId":"screen","template":"grid","gap":10,"expectedRevision":1}`)
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), "\"preview_id\"") || !strings.Contains(preview.Body.String(), "\"screen_id\":\"screen\"") {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	api.LayoutAccess = grantedAccess{granted: false}
	candidates = layoutCall(api, "window_layout_candidates", "{}")
	if candidates.Code != http.StatusOK {
		t.Fatalf("refresh: %d %s", candidates.Code, candidates.Body.String())
	}
	var snapshot map[string]any
	if err := json.Unmarshal(candidates.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	preview = layoutCall(api, "window_layout_preview", `{"selection":["id0"],"screenId":"screen","template":"grid","gap":10,"expectedRevision":2}`)
	if preview.Code != http.StatusBadRequest || !strings.Contains(preview.Body.String(), "辅助功能权限不可用") {
		t.Fatalf("denied preview: %d %s", preview.Code, preview.Body.String())
	}
}

func TestLayoutRulesResolveAndSaveCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.Layout = layout.NewStore()
	api.LayoutAccess = grantedAccess{granted: true}
	api.LayoutRulesPath = filepath.Join(t.TempDir(), "window-layouts.v1.json")
	display := layout.DisplayArea{ScreenID: "screen", Rect: layout.Rect{X: 0, Y: 24, Width: 1440, Height: 900}, Scale: 2}
	window := layout.WindowCandidate{WindowID: "id0", AgentID: "codex", Application: "Codex", Title: "main", Rect: layout.Rect{X: 40, Y: 40, Width: 600, Height: 400}, Movable: true, Resizable: true}
	api.LayoutEnumerate = func() (LayoutProbe, error) {
		return LayoutProbe{Displays: []layout.DisplayArea{display}, Windows: []layout.WindowCandidate{window}}, nil
	}
	if got := layoutCall(api, "window_layout_candidates", "{}"); got.Code != http.StatusOK {
		t.Fatalf("candidates: %d %s", got.Code, got.Body.String())
	}
	ruleData := `{"schema_version":1,"revision":1,"items":[{"id":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","name":"组合","tools":["codex"],"template":"grid","gap":10,"screen_preference":"primary"}]}`
	if err := os.WriteFile(api.LayoutRulesPath, []byte(ruleData), 0o600); err != nil {
		t.Fatal(err)
	}
	resolved := layoutCall(api, "window_layout_resolve_rule", `{"id":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","expectedRulesRevision":1,"expectedRevision":1}`)
	if resolved.Code != http.StatusOK || !strings.Contains(resolved.Body.String(), "\"selection\":[\"id0\"]") || !strings.Contains(resolved.Body.String(), "\"needs_selection\":false") {
		t.Fatalf("resolve: %d %s", resolved.Code, resolved.Body.String())
	}
	saved := layoutCall(api, "window_layout_save_rule", `{"name":"工作","selection":["id0"],"screenId":"screen","template":"grid","gap":10,"expectedRevision":1,"expectedRulesRevision":1}`)
	if saved.Code != http.StatusOK || !strings.Contains(saved.Body.String(), "\"revision\":2") || !strings.Contains(saved.Body.String(), "\"tools\":[\"codex\"]") || !strings.Contains(saved.Body.String(), "\"screen_preference\":\"primary\"") {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	duplicate := layoutCall(api, "window_layout_save_rule", `{"name":"工作","selection":["id0"],"screenId":"screen","template":"grid","gap":10,"expectedRevision":1,"expectedRulesRevision":2}`)
	if duplicate.Code != http.StatusBadRequest || !strings.Contains(duplicate.Body.String(), "已有同名规则") {
		t.Fatalf("duplicate: %d %s", duplicate.Code, duplicate.Body.String())
	}
}

type pageFakeHandle struct {
	candidate layout.WindowCandidate
	writes    int
}

func (h *pageFakeHandle) CollisionDomain() (*layout.Domain, bool) { return nil, false }

func (h *pageFakeHandle) Inspect() (layout.WindowCandidate, layout.InspectError) {
	value := h.candidate
	value.Rect = h.candidate.Rect
	return value, layout.InspectError{}
}

func (h *pageFakeHandle) Write(target layout.Rect) layout.WriteResult {
	h.writes++
	h.candidate.Rect = target
	actual := target
	return layout.WriteResult{Actual: &actual}
}

func TestLayoutApplyAndUndoCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.Layout = layout.NewStore()
	api.LayoutAccess = grantedAccess{granted: true}
	api.LayoutJournalPath = filepath.Join(t.TempDir(), "history.json")
	display := layout.DisplayArea{ScreenID: "screen", Rect: layout.Rect{X: 0, Y: 24, Width: 1440, Height: 900}, Scale: 2}
	handle := &pageFakeHandle{candidate: layout.WindowCandidate{WindowID: "id0", AgentID: "codex", Application: "Codex", Title: "main", Rect: layout.Rect{X: 40, Y: 40, Width: 600, Height: 400}, Movable: true, Resizable: true}}
	enumerate := func() (LayoutProbe, error) {
		return LayoutProbe{Displays: []layout.DisplayArea{display}, Windows: []layout.WindowCandidate{handle.InspectCandidate()}, Handles: map[string]layout.Handle{"id0": handle}}, nil
	}
	api.LayoutEnumerate = enumerate
	if got := layoutCall(api, "window_layout_candidates", "{}"); got.Code != http.StatusOK {
		t.Fatalf("candidates: %d %s", got.Code, got.Body.String())
	}
	preview := layoutCall(api, "window_layout_preview", `{"selection":["id0"],"screenId":"screen","template":"grid","gap":10,"expectedRevision":1}`)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	var previewBody struct {
		PreviewID string `json:"preview_id"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &previewBody); err != nil {
		t.Fatal(err)
	}
	applied := layoutCall(api, "window_layout_apply", `{"previewId":"`+previewBody.PreviewID+`","expectedRevision":1}`)
	if applied.Code != http.StatusOK || !strings.Contains(applied.Body.String(), "\"status\":\"applied\"") || !strings.Contains(applied.Body.String(), "\"record_id\"") {
		t.Fatalf("apply: %d %s", applied.Code, applied.Body.String())
	}
	var resultBody struct {
		OperationID string `json:"operation_id"`
	}
	if err := json.Unmarshal(applied.Body.Bytes(), &resultBody); err != nil {
		t.Fatal(err)
	}
	undo := layoutCall(api, "window_layout_undo", `{"operationId":"`+resultBody.OperationID+`","forceIds":[]}`)
	if undo.Code != http.StatusOK || !strings.Contains(undo.Body.String(), "\"status\":\"restored\"") {
		t.Fatalf("undo: %d %s", undo.Code, undo.Body.String())
	}
	if handle.writes != 2 {
		t.Fatalf("writes: %d", handle.writes)
	}
	replay := layoutCall(api, "window_layout_apply", `{"previewId":"`+previewBody.PreviewID+`","expectedRevision":1}`)
	if replay.Code != http.StatusBadRequest || !strings.Contains(replay.Body.String(), "请先预览窗口布局") {
		t.Fatalf("replay: %d %s", replay.Code, replay.Body.String())
	}
}

func TestLayoutRecoveryPreviewCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.Layout = layout.NewStore()
	api.LayoutAccess = grantedAccess{granted: true}
	api.LayoutJournalPath = filepath.Join(t.TempDir(), "history.json")
	journal := layoutstore.NewJournalStore(api.LayoutJournalPath)
	before := layoutstore.Rect{X: 40, Y: 40, Width: 600, Height: 400}
	ticket, err := journal.Begin([]layoutstore.Input{{WindowID: "w", AgentID: "codex", Before: before, Target: before}}, nil, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := journal.Finish(ticket, nil); err != nil {
		t.Fatal(err)
	}
	history, err := journal.List()
	if err != nil || len(history.Items) != 1 {
		t.Fatalf("history: %+v %v", history, err)
	}
	display := layout.DisplayArea{ScreenID: "screen", Rect: layout.Rect{X: 0, Y: 24, Width: 1440, Height: 900}, Scale: 2}
	handle := &pageFakeHandle{candidate: layout.WindowCandidate{WindowID: "win-current", AgentID: "codex", Application: "Codex", Title: "main", Rect: layout.Rect{X: 300, Y: 200, Width: 500, Height: 300}, Movable: true, Resizable: true}}
	api.LayoutEnumerate = func() (LayoutProbe, error) {
		return LayoutProbe{Displays: []layout.DisplayArea{display}, Windows: []layout.WindowCandidate{handle.InspectCandidate()}, Handles: map[string]layout.Handle{"win-current": handle}}, nil
	}
	if got := layoutCall(api, "window_layout_candidates", "{}"); got.Code != http.StatusOK {
		t.Fatalf("candidates: %d %s", got.Code, got.Body.String())
	}
	recovery := layoutCall(api, "window_layout_recovery_preview", `{"recordId":"`+history.Items[0].ID+`","slotId":"`+history.Items[0].Slots[0].ID+`","windowId":"win-current","historyRevision":"`+history.Revision+`","expectedRevision":1}`)
	if recovery.Code != http.StatusOK || !strings.Contains(recovery.Body.String(), "\"target\":{\"x\":40,\"y\":40") || !strings.Contains(recovery.Body.String(), "\"applicable\":true") {
		t.Fatalf("recovery: %d %s", recovery.Code, recovery.Body.String())
	}
	stale := layoutCall(api, "window_layout_recovery_preview", `{"recordId":"`+history.Items[0].ID+`","slotId":"`+history.Items[0].Slots[0].ID+`","windowId":"win-current","historyRevision":"stale","expectedRevision":1}`)
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "历史已变化，请刷新后核对") {
		t.Fatalf("stale: %d %s", stale.Code, stale.Body.String())
	}
}

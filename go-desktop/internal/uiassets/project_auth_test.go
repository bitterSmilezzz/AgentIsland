//go:build darwin && cgo

package uiassets

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"agentisland.local/core/projectauth"
	"agentisland.local/core/tasks"
)

type testPolicyAnchor struct{ body []byte }

func (anchor *testPolicyAnchor) Read() ([]byte, error) { return anchor.body, nil }
func (anchor *testPolicyAnchor) Write(body []byte) error {
	anchor.body = bytes.Clone(body)
	return nil
}

type testProjectPicker struct {
	root  string
	calls int
}

func (picker *testProjectPicker) PickDirectory(string, string) (string, bool, error) {
	picker.calls++
	return picker.root, true, nil
}

func TestProjectAuthorizationCommands(t *testing.T) {
	dir := t.TempDir()
	anchor := &testPolicyAnchor{}
	store, err := projectauth.NewStoreWithAnchor(dir, anchor)
	if err != nil {
		t.Fatal(err)
	}
	picker := &testProjectPicker{root: t.TempDir()}
	api := &API{TasksPath: filepath.Join(dir, "tasks.json"), ProjectAuth: projectauth.NewConsentService(store), ProjectPicker: picker}
	board, err := (tasks.WriteStore{Path: api.TasksPath}).ProjectCreate("Synthetic project", 0)
	if err != nil {
		t.Fatal(err)
	}
	projectID := board.Projects[0].ID
	handler := Handler(api)
	call := func(command string, args map[string]any, status int, result any) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"cmd": command, "args": args})
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/api/invoke", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("%s returned %d, want %d: %s", command, response.Code, status, response.Body.String())
		}
		if result != nil {
			if err := json.Unmarshal(response.Body.Bytes(), result); err != nil {
				t.Fatalf("decode %s: %v", command, err)
			}
		}
	}
	var reply tasks.Error
	call("task_project_authorization_snapshot", map[string]any{"projectId": "30000000-0000-4000-8000-000000000099"}, http.StatusConflict, &reply)
	if reply.Code != "unknown_project" {
		t.Fatalf("unknown project returned %+v", reply)
	}
	var view projectauth.View
	call("task_project_authorization_snapshot", map[string]any{"projectId": projectID}, http.StatusOK, &view)
	if view.Status != projectauth.StatusNotAuthorized || view.PolicyRevision != 0 || view.Roles == nil {
		t.Fatalf("initial view: %+v", view)
	}
	choose := map[string]any{"projectId": projectID, "expectedPolicyRevision": 1}
	call("task_project_authorization_choose_root", choose, http.StatusConflict, &reply)
	if reply.Code != "project_policy_revision_conflict" || picker.calls != 0 {
		t.Fatalf("stale request opened picker: %+v, calls=%d", reply, picker.calls)
	}
	choose["expectedPolicyRevision"] = 0
	var candidate projectauth.Candidate
	call("task_project_authorization_choose_root", choose, http.StatusOK, &candidate)
	if candidate.Token == "" || candidate.ProjectID != projectID || anchor.body != nil {
		t.Fatalf("choose granted permission or omitted candidate: %+v", candidate)
	}
	if _, err := os.Stat(filepath.Join(dir, "managed-run-authorization.v1.json")); !os.IsNotExist(err) {
		t.Fatalf("preview wrote a policy: %v", err)
	}
	call("task_project_authorization_cancel_consent", map[string]any{"token": candidate.Token}, http.StatusOK, nil)
	confirm := map[string]any{"projectId": projectID, "candidateToken": candidate.Token, "roles": []string{"planner"}, "historyCaptureEnabled": false, "expectedPolicyRevision": 0}
	call("task_project_authorization_confirm", confirm, http.StatusConflict, &reply)
	if reply.Code != "project_consent_candidate_missing" {
		t.Fatalf("canceled candidate still usable: %+v", reply)
	}
	call("task_project_authorization_choose_root", choose, http.StatusOK, &candidate)
	confirm["candidateToken"] = candidate.Token
	call("task_project_authorization_confirm", confirm, http.StatusOK, &view)
	if view.Status != projectauth.StatusAuthorized || view.PolicyRevision != 1 || view.RootPath == nil || view.HistoryCaptureEnabled {
		t.Fatalf("confirmed view: %+v", view)
	}
	deleteArgs := map[string]any{"projectId": projectID, "expectedRevision": board.Revision}
	call("task_project_delete", deleteArgs, http.StatusBadRequest, &reply)
	if reply.Code != "project_authorized" {
		t.Fatalf("authorized project deletion returned %+v", reply)
	}
	call("task_project_authorization_set_history", map[string]any{"projectId": projectID, "enabled": true, "expectedPolicyRevision": 1}, http.StatusOK, &view)
	if !view.HistoryCaptureEnabled || view.PolicyRevision != 2 || *view.HistoryPolicyVersion != 2 || *view.GrantVersion != 1 {
		t.Fatalf("history update changed the wrong version: %+v", view)
	}
	call("task_project_authorization_revoke", map[string]any{"projectId": projectID, "expectedPolicyRevision": 2}, http.StatusOK, &view)
	if view.Status != projectauth.StatusNotAuthorized || view.PolicyRevision != 3 || view.RootPath != nil || len(view.Roles) != 0 || view.HistoryCaptureEnabled {
		t.Fatalf("revoked view: %+v", view)
	}
	var after tasks.Data
	call("task_project_delete", deleteArgs, http.StatusOK, &after)
	if len(after.Projects) != 0 {
		t.Fatalf("revoked project remained on board: %+v", after.Projects)
	}
}

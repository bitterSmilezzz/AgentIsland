package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/agents"
	"agentisland.local/core/tasks"
)

func observedChoice(t *testing.T, path string, fingerprint string) tasks.ObservedChoice {
	t.Helper()
	profile, ok := agents.Find("codex")
	if !ok {
		t.Fatal("codex profile missing")
	}
	choice, ok := tasks.ObserveSession(profile, path, "", nil, tasks.SessionSignal{Kind: "completed", Fingerprint: fingerprint})
	if !ok {
		t.Fatal("fixture observation refused")
	}
	return choice
}
func TestObservedSessionCommandsUseTheServerSample(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TasksPath = filepath.Join(t.TempDir(), "tasks.v1.json")
	var launched []agents.Target
	api.LaunchSession = func(target agents.Target) error {
		launched = append(launched, target)
		return nil
	}
	invoke := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	unpublished := invoke(`{"cmd":"task_sources","args":{}}`)
	if unpublished.Code != http.StatusServiceUnavailable || !strings.Contains(unpublished.Body.String(), "未接入实时会话观测") {
		t.Fatalf("unpublished sample must be distinct from empty: %d %s", unpublished.Code, unpublished.Body.String())
	}
	first := observedChoice(t, "/fixture/rollout-019c6e27-e55b-73d1-87d8-4e01f1f75043.jsonl", "one")
	second := observedChoice(t, "/fixture/rollout-11111111-2222-4333-8444-555555555555.jsonl", "two")
	api.ObservedSources.Publish([]tasks.ObservedChoice{first})
	listed := invoke(`{"cmd":"task_sources","args":{}}`)
	if listed.Code != http.StatusOK || !strings.Contains(listed.Body.String(), first.Source.SessionID) {
		t.Fatalf("task sources: %d %s", listed.Code, listed.Body.String())
	}
	if strings.Contains(listed.Body.String(), "/fixture/") {
		t.Fatal("observation response leaked a transcript path")
	}
	open := invoke(`{"cmd":"session_open_observed","args":{"source":` + observedJSON(t, first.Source) + `}}`)
	if open.Code != http.StatusOK || len(launched) != 1 || !launched[0].ExactSession {
		t.Fatalf("observed open: %d %s", open.Code, open.Body.String())
	}
	stale := invoke(`{"cmd":"session_open_observed","args":{"source":` + observedJSON(t, second.Source) + `}}`)
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "已变化") {
		t.Fatalf("stale open: %d %s", stale.Code, stale.Body.String())
	}
	if len(launched) != 1 {
		t.Fatal("stale click opened a different session")
	}
	api.ObservedSources.Publish(nil)
	empty := invoke(`{"cmd":"task_sources","args":{}}`)
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), "[]") {
		t.Fatalf("empty sample: %d %s", empty.Code, empty.Body.String())
	}
}
func TestTaskLinkSourceRequiresTheCurrentObservation(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TasksPath = filepath.Join(t.TempDir(), "tasks.v1.json")
	if err := os.MkdirAll(filepath.Dir(api.TasksPath), 0o700); err != nil {
		t.Fatal(err)
	}
	invoke := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	observed := observedChoice(t, "/fixture/rollout-019c6e27-e55b-73d1-87d8-4e01f1f75043.jsonl", "one")
	api.ObservedSources.Publish([]tasks.ObservedChoice{observed})

	create := invoke(`{"cmd":"task_create","args":{"title":"Fixture task","expectedRevision":0}}`)
	if create.Code != http.StatusOK {
		t.Fatalf("create: %d %s", create.Code, create.Body.String())
	}
	var data tasks.Data
	if err := json.Unmarshal(create.Body.Bytes(), &data); err != nil || len(data.Tasks) != 1 {
		t.Fatalf("created task: %s %v", create.Body.String(), err)
	}
	taskID := data.Tasks[0].ID
	staleArgs := `{"cmd":"task_link_source","args":{"id":"` + taskID + `","agent":"codex","sessionId":"` + strings.Repeat("0", 64) + `","expectedRevision":` + observedRevisionJSON(data.Revision) + `}}`
	stale := invoke(staleArgs)
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "已更新") {
		t.Fatalf("stale link: %d %s", stale.Code, stale.Body.String())
	}
	linked := invoke(`{"cmd":"task_link_source","args":{"id":"` + taskID + `","agent":"codex","sessionId":"` + observed.Source.SessionID + `","expectedRevision":` + observedRevisionJSON(data.Revision) + `}}`)
	if linked.Code != http.StatusOK {
		t.Fatalf("link: %d %s", linked.Code, linked.Body.String())
	}
	var after tasks.Data
	if err := json.Unmarshal(linked.Body.Bytes(), &after); err != nil || len(after.Tasks) != 1 || after.Tasks[0].Source == nil || after.Tasks[0].Source.SessionID != observed.Source.SessionID {
		t.Fatalf("linked task: %s %v", linked.Body.String(), err)
	}
}
func observedJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
func observedRevisionJSON(value uint64) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

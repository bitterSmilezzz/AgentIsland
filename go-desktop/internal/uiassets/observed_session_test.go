package uiassets

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/agents"
	"agentisland.local/core/sessioncatalog"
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
func TestCodexObservationProjectsBoundTaskAndReadsTheSameEvent(t *testing.T) {
	const thread = "11111111-2222-4333-8444-555555555555"
	const header = `{"type":"session_meta","payload":{"id":"` + thread + `"}}`
	const question = `{"type":"response_item","payload":{"type":"function_call","name":"request_user_input","call_id":"call-1","arguments":"{\"questions\":[{\"question\":\"是否继续？\"}]}"}}`
	const replied = `{"type":"response_item","payload":{"type":"function_call_output","call_id":"call-1"}}`
	const complete = `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-1","last_agent_message":"当前运行结果"}}`
	const failed = `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"turn-1","last_agent_message":"失败的结果","error":"synthetic"}}`
	dir := t.TempDir()
	api := fixtureAPI(t, 0)
	api.TasksPath = filepath.Join(dir, "tasks.v1.json")
	api.SourceCodexHome = filepath.Join(dir, "codex")
	sessions := filepath.Join(api.SourceCodexHome, "sessions", "2026", "12", "03")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessions, "rollout-"+thread+".jsonl")
	now := time.Unix(1_800_000_000, 0)
	observation := func(events ...string) (tasks.ObservedChoice, bool) {
		t.Helper()
		if err := os.WriteFile(path, []byte(header+"\n"+strings.Join(events, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
		return sessioncatalog.ObserveCodexArtifact(api.SourceCodexHome, path, now, time.Minute)
	}
	load := func() tasks.Data {
		t.Helper()
		data, err := (tasks.Store{Path: api.TasksPath}).Load()
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write := tasks.WriteStore{Path: api.TasksPath}
	created, err := write.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	choice, ok := observation(question)
	if !ok {
		t.Fatal("clear Codex question not selected")
	}
	api.PublishCodexObservation(&choice, now.UnixMilli())
	if data := load(); data.Revision != created.Revision || len(data.Runs) != 0 {
		t.Fatal("unbound observation wrote a task")
	}
	if response := layoutCall(api, "task_sources", "{}"); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), choice.Source.SessionID) || strings.Contains(response.Body.String(), "是否继续") {
		t.Fatal("source sample missing or leaked event body")
	}
	link := layoutCall(api, "task_link_source", fmt.Sprintf(`{"id":%q,"agent":"codex","sessionId":%q,"expectedRevision":%d}`, created.Tasks[0].ID, choice.Source.SessionID, created.Revision))
	if link.Code != http.StatusOK {
		t.Fatalf("link: %d %s", link.Code, link.Body.String())
	}
	api.PublishCodexObservation(&choice, now.UnixMilli())
	waiting := load()
	if len(waiting.Runs) != 1 || waiting.Runs[0].Status != "waiting" || len(waiting.EventReceipts) != 1 || len(waiting.Attentions) != 1 || !waiting.Attentions[0].Observed || len(waiting.Artifacts) != 1 {
		t.Fatal("observed question and its receipt were not applied together")
	}
	artifact := waiting.Artifacts[0]
	if artifact.EventRef == nil || artifact.LocalContent != nil {
		t.Fatal("question did not store a source-only reference")
	}
	args := fmt.Sprintf(`{"id":%q,"runId":%q,"artifactId":%q,"expectedRevision":%d}`, waiting.Tasks[0].ID, artifact.RunID, artifact.ID, waiting.Revision)
	if response := layoutCall(api, "task_artifact_content", args); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "是否继续？") {
		t.Fatalf("projected reference did not read its own body: %d", response.Code)
	}
	if body, err := os.ReadFile(api.TasksPath); err != nil || strings.Contains(string(body), "是否继续") || strings.Contains(string(body), path) || strings.Contains(string(body), "call-1") {
		t.Fatal("task document stored source data beyond the allowed reference")
	}
	api.PublishCodexObservation(&choice, now.UnixMilli())
	rewritten, ok := observation(strings.Replace(question, "是否继续？", "这次改写", 1))
	if !ok {
		t.Fatal("modified selected event not observed")
	}
	restarted := fixtureAPI(t, 0)
	restarted.TasksPath = api.TasksPath
	if updated, err := restarted.projectCodexObservation(&rewritten, now.UnixMilli()); err != nil || updated != nil {
		t.Fatalf("persisted receipt did not deduplicate after restart: %v", err)
	}
	if data := load(); data.Revision != waiting.Revision || len(data.EventReceipts) != 1 {
		t.Fatal("repeat or rewrite reopened the same event")
	}
	if _, ok := observation(question, replied, complete, failed); ok {
		t.Fatal("failed selection borrowed the earlier successful event with the same turn ID")
	}
	reply, ok := observation(question, replied, complete)
	if !ok {
		t.Fatal("successful result not selected")
	}
	api.PublishCodexObservation(&reply, now.UnixMilli())
	ready := load()
	if len(ready.Runs) != 1 || ready.Runs[0].Status != "ready" || ready.Attentions[0].State != "expired" || len(ready.EventReceipts) != 2 || len(ready.Artifacts) != 2 {
		t.Fatal("completed result did not update that run and expire its question")
	}
	next, ok := observation(complete, strings.Replace(complete, "turn-1", "turn-2", 1))
	if !ok {
		t.Fatal("next result not selected")
	}
	api.PublishCodexObservation(&next, now.UnixMilli())
	after := load()
	if len(after.Runs) != 2 || len(after.EventReceipts) != 3 || after.Runs[0].ID != ready.Runs[0].ID || after.Runs[0].Revision != ready.Runs[0].Revision {
		t.Fatal("a distinct completion overwrote prior run history")
	}
	if _, ok := sessioncatalog.ObserveCodexArtifact(api.SourceCodexHome, path, now.Add(2*time.Minute), time.Minute); ok {
		t.Fatal("stale source remained eligible")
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

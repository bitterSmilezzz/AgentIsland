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
	"agentisland.local/core/plan"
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
	api.PublishTaskObservations([]tasks.ObservedChoice{choice}, now.UnixMilli())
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
	api.PublishTaskObservations([]tasks.ObservedChoice{choice}, now.UnixMilli())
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
	api.PublishTaskObservations([]tasks.ObservedChoice{choice}, now.UnixMilli())
	rewritten, ok := observation(strings.Replace(question, "是否继续？", "这次改写", 1))
	if !ok {
		t.Fatal("modified selected event not observed")
	}
	restarted := fixtureAPI(t, 0)
	restarted.TasksPath = api.TasksPath
	if updated, err := restarted.projectTaskObservations([]tasks.ObservedChoice{rewritten}, now.UnixMilli()); err != nil || updated != nil {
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
	api.PublishTaskObservations([]tasks.ObservedChoice{reply}, now.UnixMilli())
	ready := load()
	if len(ready.Runs) != 1 || ready.Runs[0].Status != "ready" || ready.Attentions[0].State != "expired" || len(ready.EventReceipts) != 2 || len(ready.Artifacts) != 2 {
		t.Fatal("completed result did not update that run and expire its question")
	}
	next, ok := observation(complete, strings.Replace(complete, "turn-1", "turn-2", 1))
	if !ok {
		t.Fatal("next result not selected")
	}
	api.PublishTaskObservations([]tasks.ObservedChoice{next}, now.UnixMilli())
	after := load()
	if len(after.Runs) != 2 || len(after.EventReceipts) != 3 || after.Runs[0].ID != ready.Runs[0].ID || after.Runs[0].Revision != ready.Runs[0].Revision {
		t.Fatal("a distinct completion overwrote prior run history")
	}
	if _, ok := sessioncatalog.ObserveCodexArtifact(api.SourceCodexHome, path, now.Add(2*time.Minute), time.Minute); ok {
		t.Fatal("stale source remained eligible")
	}
}

func TestTaskObservationBatchIncludesExactClaudeGateAndCodexResult(t *testing.T) {
	const thread = "11111111-2222-4333-8444-555555555555"
	const uuid = "123e4567-e89b-12d3-a456-426614174000"
	dir := t.TempDir()
	api := fixtureAPI(t, 0)
	api.TasksPath = filepath.Join(dir, "tasks.v1.json")
	api.SourceClaudeHome = filepath.Join(dir, "claude")
	projects := filepath.Join(api.SourceClaudeHome, "projects", "fixture")
	if err := os.MkdirAll(projects, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(projects, thread+".jsonl")
	now := time.Unix(1_800_000_000, 0)
	row := func(kind string, side bool, id, session string, blocks ...any) map[string]any {
		return map[string]any{"type": kind, "isSidechain": side, "uuid": id, "sessionId": session, "message": map[string]any{"role": kind, "content": blocks}}
	}
	tool := func(name, id string, input map[string]any) map[string]any {
		return map[string]any{"type": "tool_use", "name": name, "id": id, "input": input}
	}
	header := row("user", false, uuid, thread, map[string]any{"type": "text", "text": "合成任务"})
	ask := row("assistant", false, uuid, thread, tool("AskUserQuestion", "question-1", map[string]any{
		"questions": []any{map[string]any{"question": "请选择", "options": []any{map[string]any{"label": "继续"}}}},
	}), tool("Read", "ordinary-tool", map[string]any{}))
	foreign := row("user", false, uuid, "22222222-2222-4333-8444-555555555555", map[string]any{"type": "tool_result", "tool_use_id": "question-1"})
	sidechain := row("user", true, uuid, thread, map[string]any{"type": "tool_result", "tool_use_id": "question-1"})
	answer := row("user", false, uuid, thread, map[string]any{"type": "tool_result", "tool_use_id": "question-1"})
	plan := row("assistant", false, uuid, thread, tool("ExitPlanMode", "plan-1", map[string]any{"planFilePath": "outside-plan"}))
	complete := row("assistant", false, "323e4567-e89b-12d3-a456-426614174000", thread, map[string]any{"type": "text", "text": "原结果"})
	complete["message"].(map[string]any)["stop_reason"] = "end_turn"
	selectChoice := func(rows ...map[string]any) tasks.ObservedChoice {
		t.Helper()
		var lines []string
		for _, value := range append([]map[string]any{header}, rows...) {
			lines = append(lines, observedJSON(t, value))
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
		choice, ok := sessioncatalog.ObserveClaudeArtifact(api.SourceClaudeHome, path, now, time.Minute)
		if !ok {
			t.Fatal("expected a verified Claude event")
		}
		return choice
	}
	newPrompt := row("user", false, uuid, thread, map[string]any{"type": "text", "text": "下一回合"})
	if err := os.WriteFile(path, []byte(observedJSON(t, header)+"\n"+observedJSON(t, complete)+"\n"+observedJSON(t, newPrompt)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, now, now); err != nil {
		t.Fatal(err)
	}
	if _, ok := sessioncatalog.ObserveClaudeArtifact(api.SourceClaudeHome, path, now, time.Minute); ok {
		t.Fatal("a newer main-session user turn did not retire the previous result")
	}
	claude := selectChoice(ask, foreign, sidechain)
	if claude.Observation.Kind == nil || *claude.Observation.Kind != "answer" || claude.Observation.Artifact == nil {
		t.Fatal("foreign tool result closed a main-session question")
	}
	codex := observedChoice(t, "/fixture/rollout-019c6e27-e55b-73d1-87d8-4e01f1f75043.jsonl", "result-one")
	codex.Observation.Artifact = &tasks.ArtifactEvidence{Kind: "result_review", EventRef: strings.Repeat("a", 64)}
	store := tasks.WriteStore{Path: api.TasksPath}
	codexTask, err := store.Create("Codex 任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	claudeTask, err := store.Create("Claude 任务", nil, codexTask.Revision, 2)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := store.Link(codexTask.Tasks[0].ID, codex.Source, claudeTask.Revision, 3)
	if err != nil {
		t.Fatal(err)
	}
	bound, err = store.Link(claudeTask.Tasks[1].ID, claude.Source, bound.Revision, 4)
	if err != nil {
		t.Fatal(err)
	}
	current, err := api.projectTaskObservations([]tasks.ObservedChoice{codex, claude}, now.UnixMilli())
	if err != nil || current == nil || current.Revision != bound.Revision+1 || len(current.EventReceipts) != 2 || len(current.Artifacts) != 2 || len(current.Attentions) != 1 || current.Attentions[0].Kind != "answer" {
		t.Fatalf("snapshot did not atomically project both sources: %v", err)
	}
	choices, err := api.ObservedSources.List()
	if err != nil || len(choices) != 2 {
		t.Fatal("one source was lost from the live list")
	}
	artifact := current.Artifacts[1]
	response := layoutCall(api, "task_artifact_content", fmt.Sprintf(`{"id":%q,"runId":%q,"artifactId":%q,"expectedRevision":%d}`, current.Tasks[1].ID, artifact.RunID, artifact.ID, current.Revision))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "请选择") {
		t.Fatal("projected Claude question is not readable")
	}
	gate := selectChoice(ask, answer, plan)
	if gate.Observation.Kind == nil || *gate.Observation.Kind != "plan_approval" || gate.Observation.Artifact != nil {
		t.Fatal("path-only plan needs a gate without a body reference")
	}
	updated, err := api.projectTaskObservations([]tasks.ObservedChoice{gate}, now.UnixMilli())
	if err != nil || updated == nil || len(updated.Artifacts) != 2 || len(updated.Attentions) != 2 || updated.Attentions[0].State != "expired" || updated.Attentions[1].ArtifactID != nil || updated.Attentions[1].State != "open" {
		t.Fatalf("missing plan body did not preserve only its gate: %v", err)
	}
	completion := selectChoice(ask, answer, plan, complete)
	ready, err := api.projectTaskObservations([]tasks.ObservedChoice{completion}, now.UnixMilli())
	if err != nil || ready == nil || ready.Runs[1].Status != "ready" || len(ready.Artifacts) != 3 || ready.Attentions[1].State != "expired" {
		t.Fatalf("main result did not close the gate and mark ready: %v", err)
	}
	complete["message"].(map[string]any)["content"] = []any{map[string]any{"type": "text", "text": "原消息改写"}}
	rewritten := selectChoice(complete)
	if rewritten.Observation.Artifact.EventRef == completion.Observation.Artifact.EventRef {
		t.Fatal("rewritten Claude message kept the same content version")
	}
	restarted := fixtureAPI(t, 0)
	restarted.TasksPath = api.TasksPath
	if replay, err := restarted.projectTaskObservations([]tasks.ObservedChoice{rewritten}, now.UnixMilli()); err != nil || replay != nil {
		t.Fatalf("same Claude message reopened after restart: %v", err)
	}
}

// planIdentityReadable reports whether this build can actually read the identity
// fields for a real file. It asks the product, not a constant: only the same code
// the capture uses answers the question the gate depends on.
func planIdentityReadable(t *testing.T) bool {
	t.Helper()
	store := plan.NewStore()
	const session = "11111111-2222-4333-8444-555555555555"
	path := filepath.Join(t.TempDir(), session+".jsonl")
	// The product's write path, not os.WriteFile: on an elevated Windows token the
	// default owner is BUILTIN\\Administrators, so the source would be refused on
	// ownership before identity was ever read, and this probe would misreport that
	// as "identity reads all zeros".
	if err := plan.WriteOwnedFile(path, []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	if err := store.Enable([]string{filepath.Dir(path)}); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "ExitPlanMode",
		"session_id": session, "tool_use_id": "probe-call", "transcript_path": path,
		"tool_input": map[string]any{"plan": "probe"}}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(encoded, time.Now()); err != nil {
		// Only the identity refusal answers this question. Any other error means the
		// probe payload or the fixture is wrong, and reporting it as "this build
		// cannot read identity" would point the next reader at the wrong layer.
		if err == plan.ErrorSource {
			return false
		}
		t.Fatalf("identity probe failed for an unexpected reason: %v", err)
	}
	return true
}

// planCaptureGate is the platform contract for the plan-capture tests.
//
// The capture store refuses a source whose device/inode cannot be read: those
// zeros cannot tell a file from a later replacement at the same path, so the
// identity is unverifiable and resolveSource fails closed (see
// go-core/plan/identity_other.go, which is the !darwin branch). That is a
// deliberate design, not a broken install: on such a host the store must report
// plan.ErrorSource, and the test asserts exactly that instead of skipping.
func planCaptureGate(t *testing.T) bool {
	t.Helper()
	// The capability claim is probed even when it says yes. A build that reports
	// availability but cannot actually read the fields would leave every identity
	// zero, and resolveSource would refuse every source — the gates below would then
	// assert "refused" and pass, hiding an implementation that captured nothing.
	// This is exactly what happened with a Windows handle opened for no access.
	readable := planIdentityReadable(t)
	if plan.SourceIdentityAvailable() {
		if !readable {
			t.Fatal("this build claims file identity, yet it reads all zeros")
		}
		return true
	}
	if readable {
		// The other direction: a build that reads identity but reports unavailable
		// would leave the capture refused for no reason.
		t.Fatal("this build reads file identity, yet reports it unavailable")
	}
	store := plan.NewStore()
	const session = "11111111-2222-4333-8444-555555555555"
	path := filepath.Join(t.TempDir(), session+".jsonl")
	// The product's write path, not os.WriteFile: on an elevated Windows token the
	// default owner is BUILTIN\\Administrators, so the source would be refused on
	// ownership before identity was ever read, and this probe would misreport that
	// as "identity reads all zeros".
	if err := plan.WriteOwnedFile(path, []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	if err := store.Enable([]string{filepath.Dir(path)}); err != nil {
		t.Fatal(err)
	}
	// The identifiers must satisfy parsePayload, otherwise the payload is refused
	// as ErrorInvalid before the source is ever resolved and this probe would
	// assert the wrong refusal: sessionID wants a canonical 36-character UUID.
	payload := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "ExitPlanMode",
		"session_id": session, "tool_use_id": "probe-call", "transcript_path": path,
		"tool_input": map[string]any{"plan": "probe"}}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ingest(encoded, time.Now()); err != plan.ErrorSource {
		t.Fatalf("this platform must refuse the source with %v, got %v", plan.ErrorSource, err)
	}
	return false
}

func TestCapturedPlanBodyReachesTheBoundPlanGate(t *testing.T) {
	if !planCaptureGate(t) {
		return
	}
	const thread = "11111111-2222-4333-8444-555555555555"
	const uuid = "123e4567-e89b-12d3-a456-426614174000"
	dir := t.TempDir()
	api := fixtureAPI(t, 0)
	api.TasksPath = filepath.Join(dir, "tasks.v1.json")
	api.SourceClaudeHome = filepath.Join(dir, "claude")
	projects := filepath.Join(api.SourceClaudeHome, "projects", "fixture")
	// Every directory between the capture root and the file is judged by the same
	// ownership rule, so they have to be created the way the product creates them:
	// os.MkdirAll on an elevated Windows token leaves them owned by
	// BUILTIN\\Administrators, and resolveSource then refuses the source.
	for _, directory := range []string{api.SourceClaudeHome, filepath.Join(api.SourceClaudeHome, "projects"), projects} {
		if err := plan.MkdirOwned(directory); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(projects, thread+".jsonl")
	now := time.Unix(1_800_000_000, 0)
	planTool := map[string]any{"type": "tool_use", "id": "plan-1", "name": "ExitPlanMode", "input": map[string]any{"planFilePath": "outside.plan"}}
	document := map[string]any{"type": "assistant", "isSidechain": false, "uuid": uuid, "sessionId": thread, "message": map[string]any{"role": "assistant", "content": []any{planTool}}}
	row, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	// The product's write path: on an elevated Windows token os.WriteFile is owned
	// by BUILTIN\\Administrators, and resolveSource refuses that on ownership before
	// it ever reads the identity — the failure then reads as "capture: source".
	if err := plan.WriteOwnedFile(path, []byte(string(row)+"\n")); err != nil {
		t.Fatal(err)
	}
	// The capture cache keeps its own wall clock: seeding it with the pinned
	// test instant would make the remaining lifetime meaningless. The transcript
	// freshness check must use the same clock as the selection.
	captureNow := time.Now()
	if err := os.Chtimes(path, captureNow, captureNow); err != nil {
		t.Fatal(err)
	}
	captures := plan.NewStore()
	api.PlanCaptures = func() *plan.Store { return captures }
	api.Now = func() time.Time { return captureNow }
	if err := captures.Enable([]string{filepath.Join(api.SourceClaudeHome, "projects")}); err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"hook_event_name": "PreToolUse", "tool_name": "ExitPlanMode", "session_id": thread, "tool_use_id": "plan-1", "transcript_path": path, "tool_input": map[string]any{"plan": "采集到的临时方案"}}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if receipt, err := captures.Ingest(encoded, captureNow); err != nil || receipt != plan.ReceiptCaptured {
		t.Fatalf("capture: %v %v", receipt, err)
	}
	choice, ok := sessioncatalog.ObserveClaudeArtifactWithCapture(api.SourceClaudeHome, path, captureNow, time.Minute, captures.BindSelected)
	if !ok || choice.Observation.Kind == nil || *choice.Observation.Kind != "plan_approval" || choice.Observation.Artifact == nil {
		t.Fatal("captured plan did not bind to the exact gate")
	}
	store := tasks.WriteStore{Path: api.TasksPath}
	created, err := store.Create("任务", nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Link(created.Tasks[0].ID, choice.Source, created.Revision, 2); err != nil {
		t.Fatal(err)
	}
	projected, err := api.projectTaskObservations([]tasks.ObservedChoice{choice}, now.UnixMilli())
	if err != nil || projected == nil || len(projected.Artifacts) != 1 || projected.Artifacts[0].EventRef == nil {
		t.Fatalf("gate was not projected: %v", err)
	}
	if *projected.Artifacts[0].EventRef != choice.Observation.Artifact.EventRef {
		t.Fatalf("projected ref=%q captured=%q", *projected.Artifacts[0].EventRef, choice.Observation.Artifact.EventRef)
	}
	args := fmt.Sprintf(`{"id":%q,"runId":%q,"artifactId":%q,"expectedRevision":%d}`, projected.Tasks[0].ID, projected.Artifacts[0].RunID, projected.Artifacts[0].ID, projected.Revision)
	read := func() tasks.Content {
		t.Helper()
		response := layoutCall(api, "task_artifact_content", args)
		if response.Code != http.StatusOK {
			t.Fatalf("read: %d %s", response.Code, response.Body.String())
		}
		var content tasks.Content
		if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil {
			t.Fatal(err)
		}
		return content
	}
	first := read()
	if !first.Available || first.Text == nil || *first.Text != "采集到的临时方案" || first.TransientValidForMS == nil || (*first.TransientValidForMS) == 0 || (*first.TransientValidForMS) > uint64(plan.TTL.Milliseconds()) {
		t.Fatalf("captured plan was not readable with a bounded lifetime: available=%v text=%q valid=%d notice=%q", first.Available, deref(first.Text), validMS(first.TransientValidForMS), first.Notice)
	}
	api.Now = func() time.Time { return captureNow.Add(plan.TTL + time.Second) }
	if expired := read(); expired.Available || expired.Text != nil || !strings.Contains(expired.Notice, "尾窗") {
		t.Fatalf("expired capture stayed readable: %+v", expired)
	}
	api.Now = func() time.Time { return captureNow }
	captures.Disable()
	if paused := read(); paused.Available {
		t.Fatal("disabled capture cache still returned text")
	}
}

func validMS(value *uint64) uint64 {
	if value == nil {
		return 0
	}
	return *value
}

func deref(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return *value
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

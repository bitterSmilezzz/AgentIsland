package uiassets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"

	"agentisland.local/core/agents"
	"agentisland.local/core/settings"
	"agentisland.local/core/tasks"
	"agentisland.local/core/toolbudget"
	"agentisland.local/core/update"
	"agentisland.local/core/workspaces"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func fixtureAPI(t *testing.T, tasks int) *API {
	t.Helper()
	store := filepath.Join(t.TempDir(), "schedules.json")
	now := time.Now().UnixMilli()
	list := make([]any, 0, tasks)
	for i := 0; i < tasks; i++ {
		list = append(list, map[string]any{
			"id": fmt.Sprintf("job-%d", i), "overlap": "skip", "spec": map[string]any{"kind": "hourly", "minute": 0},
		})
	}
	data, err := json.Marshal(map[string]any{"schema": 1, "last_tick_ms": now, "tasks": list})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return &API{Store: store, TodosDir: t.TempDir(), SettingsDir: t.TempDir(), BootRoute: "schedules"}
}

func TestIndexCarriesTheBridgeBeforeThePageLoads(t *testing.T) {
	api := fixtureAPI(t, 0)
	index := httptest.NewRecorder()
	Handler(api).ServeHTTP(index, httptest.NewRequest(http.MethodGet, "/", nil))
	body := index.Body.String()
	if index.Code != http.StatusOK || !strings.Contains(body, "/shim.js") {
		t.Fatalf("index must inject the shim: code=%d", index.Code)
	}
	if strings.Index(body, "/shim.js") > strings.Index(body, "</head>") {
		t.Fatal("the shim must load before the document body")
	}
}

func TestInvokeReturnsTheScheduleSnapshotAndReportsTaskCount(t *testing.T) {
	api := fixtureAPI(t, 2)
	taskCount := -1
	api.OnSnapshot = func(tasks int) { taskCount = tasks }
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(SNAPSHOT_BODY))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status %d: %s", response.Code, response.Body.String())
	}
	var view struct {
		Tasks []json.RawMessage
	}
	if err := json.Unmarshal(response.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Tasks) != 2 {
		t.Fatalf("tasks=%d", len(view.Tasks))
	}
	if taskCount != 2 {
		t.Fatalf("observed task count = %d", taskCount)
	}
}

func TestUnknownCommandsFailLoudly(t *testing.T) {
	api := fixtureAPI(t, 0)
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(UNKNOWN_BODY))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), "unknown command") {
		t.Fatalf("unknown command must fail: %d %s", response.Code, response.Body.String())
	}
}

func TestCorruptStoreIsReportedNotHidden(t *testing.T) {
	api := fixtureAPI(t, 0)
	if err := os.WriteFile(api.Store, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(SNAPSHOT_BODY))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code == http.StatusOK || !strings.Contains(response.Body.String(), "corrupt") {
		t.Fatalf("corrupt store must fail: %d %s", response.Code, response.Body.String())
	}
}

func TestWorkbenchBrowserPersistsScheduleEdits(t *testing.T) {
	browserCheck := os.Getenv("AGENTISLAND_GO_BROWSER_CHECK")
	if browserCheck == "" {
		t.Skip("run scripts/test-go-desktop.py to include the browser regression")
	}
	api := fixtureAPI(t, 1)
	server := httptest.NewServer(Handler(api))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", browserCheck, "test-go-desktop-browser.mjs")
	cmd.Env = append(os.Environ(), "AGENTISLAND_GO_DESKTOP_URL="+server.URL, "AGENTISLAND_GO_DESKTOP_STORE="+api.Store)
	out, err := cmd.CombinedOutput()
	if err != nil {
		browserBlocked(t, err, out)
	}
	t.Logf("%s", out)
}

func TestInvokeRefusesNonJSONAndCrossSiteWrites(t *testing.T) {
	api := fixtureAPI(t, 1)
	before, err := os.ReadFile(api.Store)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		mediaType, fetchSite string
		status               int
	}{
		{"text/plain", "same-origin", http.StatusUnsupportedMediaType},
		{"application/json", "cross-site", http.StatusForbidden},
	} {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(REJECTED_EDIT))
		request.Header.Set("Content-Type", test.mediaType)
		request.Header.Set("Sec-Fetch-Site", test.fetchSite)
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		if response.Code != test.status {
			t.Fatalf("expected status %d, got %d", test.status, response.Code)
		}
	}
	after, err := os.ReadFile(api.Store)
	if err != nil || string(before) != string(after) {
		t.Fatalf("refused request changed the store: %v", err)
	}
}

const REJECTED_EDIT = `{"cmd":"schedule_remove","args":{"id":"job-0"}}`

func TestWorkbenchBrowserPersistsTodos(t *testing.T) {
	browserCheck := os.Getenv("AGENTISLAND_GO_BROWSER_CHECK")
	if browserCheck == "" {
		t.Skip("run scripts/test-go-desktop.py to include the browser regression")
	}
	api := fixtureAPI(t, 0)
	api.BootRoute = "todo"
	server := httptest.NewServer(Handler(api))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", browserCheck, "test-go-desktop-todos.mjs")
	cmd.Env = append(os.Environ(),
		"AGENTISLAND_GO_DESKTOP_URL="+server.URL,
		"AGENTISLAND_GO_DESKTOP_TODOS="+api.TodosDir+"/todos.json")
	out, err := cmd.CombinedOutput()
	if err != nil {
		browserBlocked(t, err, out)
	}
	t.Logf("%s", out)
}

func TestWorkbenchBrowserPersistsSettings(t *testing.T) {
	browserCheck := os.Getenv("AGENTISLAND_GO_BROWSER_CHECK")
	if browserCheck == "" {
		t.Skip("run scripts/test-go-desktop.py to include the browser regression")
	}
	api := fixtureAPI(t, 0)
	api.BootRoute = "settings"
	configPath := filepath.Join(t.TempDir(), "preview.yaml")
	config := `schema_version: 1
listen: {host: 127.0.0.1, port: 3425}
upstreams:
  - {name: up, base_url: "https://example.test/v1", auth_ref: "ENV:PREVIEW_FIXTURE", models: [sample]}
tokens:
  - {id: local, hash: "sha256:abc", allow_models: ["*"]}
routes:
  - {model: sample, strategy: order, members: [up]}
redaction:
  enabled: true
  policies: {email: pseudonym, person_name: off}
`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(Handler(api))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", browserCheck, "test-go-desktop-settings.mjs")
	cmd.Env = append(os.Environ(),
		"AGENTISLAND_GO_DESKTOP_URL="+server.URL,
		"AGENTISLAND_GO_DESKTOP_SETTINGS="+api.SettingsDir+"/settings.json",
		"AGENTISLAND_REDACT_PREVIEW_CONFIG="+configPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		browserBlocked(t, err, out)
	}
	t.Logf("%s", out)
}

func TestShellCommandsPersistToSettings(t *testing.T) {
	api := fixtureAPI(t, 0)
	call := func(command string, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(`{"cmd":"`+command+`","args":`+args+`}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}

	mode := call("set_shell_mode", `{"mode":"SIDEBAR"}`)
	if mode.Code != http.StatusOK || strings.TrimSpace(mode.Body.String()) != `"sidebar"` {
		t.Fatalf("set_shell_mode: %d %s", mode.Code, mode.Body.String())
	}
	edge := call("set_sidebar_edge", `{"edge":"left"}`)
	if edge.Code != http.StatusOK || strings.TrimSpace(edge.Body.String()) != `"left"` {
		t.Fatalf("set_sidebar_edge: %d %s", edge.Code, edge.Body.String())
	}
	// An unknown edge falls back to right, matching the Rust command.
	fallback := call("set_sidebar_edge", `{"edge":"top"}`)
	if strings.TrimSpace(fallback.Body.String()) != `"right"` {
		t.Fatalf("edge fallback: %s", fallback.Body.String())
	}
	loaded := settings.NewStore(api.SettingsDir).Load()
	if loaded.ShellMode != "sidebar" || loaded.SidebarEdge != "right" {
		t.Fatalf("settings not persisted: %+v", loaded)
	}
}

func TestLogFromUIRecordsTheWebviewLine(t *testing.T) {
	api := fixtureAPI(t, 0)
	var lines []string
	api.Logf = func(line string) { lines = append(lines, line) }
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader(`{"cmd":"log_from_ui","args":{"message":"island boot：窄条已渲染"}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusOK || len(lines) != 1 || lines[0] != "[webview] island boot：窄条已渲染" {
		t.Fatalf("log not recorded: %d %v", response.Code, lines)
	}
}

type fakeWindow struct {
	visible   bool
	shows     int
	hides     int
	destroyed bool
}

func (f *fakeWindow) Visible() bool { return f.visible }

func (f *fakeWindow) Show() {
	f.visible = true
	f.shows++
}

func (f *fakeWindow) Hide() {
	f.visible = false
	f.hides++
}

func (f *fakeWindow) Exists() bool { return !f.destroyed }

func (f *fakeWindow) Destroy() {
	f.destroyed = true
	f.visible = false
}

func TestWindowCommandsDriveTheNativeSurface(t *testing.T) {
	api := fixtureAPI(t, 0)
	window := &fakeWindow{visible: true}
	api.Window = window
	api.Workbench = window
	call := func(command string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(`{"cmd":"`+command+`","args":{}}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}

	if got := strings.TrimSpace(call("window_is_visible").Body.String()); got != "true" {
		t.Fatalf("visibility: %s", got)
	}
	call("hide_workbench")
	if window.visible || window.hides != 1 {
		t.Fatalf("hide not applied: %+v", window)
	}
	if got := strings.TrimSpace(call("window_is_visible").Body.String()); got != "false" {
		t.Fatalf("visibility after hide: %s", got)
	}
	call("show_workbench")
	if !window.visible || window.shows != 1 {
		t.Fatalf("show not applied: %+v", window)
	}
}

func TestWindowCommandsReportWhenNoWindowExists(t *testing.T) {
	api := fixtureAPI(t, 0)
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader(`{"cmd":"show_workbench","args":{}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "window control") {
		t.Fatalf("missing window must fail loudly: %d %s", response.Code, response.Body.String())
	}
}

func TestPromptCommandsRoundTripThroughTheBridge(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.PromptsLibrary = filepath.Join(t.TempDir(), "prompts.v1.json")
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(`{"cmd":"`+command+`","args":`+args+`}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	type library struct {
		Revision uint64 `json:"revision"`
		Items    []struct {
			ID    string `json:"id"`
			Draft struct {
				Name string `json:"name"`
				Body string `json:"body"`
			} `json:"draft"`
		} `json:"items"`
	}
	parse := func(response *httptest.ResponseRecorder) library {
		var value library
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatalf("bad response %d %s", response.Code, response.Body.String())
		}
		return value
	}

	if list := parse(call("prompts_list", `{}`)); list.Revision != 0 || len(list.Items) != 0 {
		t.Fatalf("initial library: %+v", list)
	}
	created := parse(call("prompt_save", `{"draft":{"name":"周报","body":"写周报"},"revision":0}`))
	if created.Revision != 1 || len(created.Items) != 1 || created.Items[0].Draft.Name != "周报" {
		t.Fatalf("create: %+v", created)
	}
	id := created.Items[0].ID
	updated := parse(call("prompt_save",
		`{"id":"`+id+`","draft":{"name":"周报","body":"改过"},"revision":1}`))
	if updated.Revision != 2 || updated.Items[0].Draft.Body != "改过" {
		t.Fatalf("update: %+v", updated)
	}
	stale := call("prompt_save", `{"draft":{"name":"别的","body":"x"},"revision":0}`)
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "已变化") {
		t.Fatalf("stale revision: %d %s", stale.Code, stale.Body.String())
	}
	secret := call("prompt_save", `{"draft":{"name":"密钥","body":"api_key=abcdefghijkl"},"revision":2}`)
	if secret.Code != http.StatusBadRequest || !strings.Contains(secret.Body.String(), "凭据") {
		t.Fatalf("credential accepted: %d %s", secret.Code, secret.Body.String())
	}
	removed := parse(call("prompt_remove", `{"id":"`+id+`","revision":2}`))
	if removed.Revision != 3 || len(removed.Items) != 0 {
		t.Fatalf("remove: %+v", removed)
	}
	// The file on disk must match the last successful response.
	data, err := os.ReadFile(api.PromptsLibrary)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk library
	if err := json.Unmarshal(data, &onDisk); err != nil || onDisk.Revision != 3 || len(onDisk.Items) != 0 {
		t.Fatalf("stored library drifted: %s", data)
	}
}

func TestPromptCommandsRequireAConfiguredLibrary(t *testing.T) {
	api := fixtureAPI(t, 0)
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader(`{"cmd":"prompts_list","args":{}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured library must fail: %d %s", response.Code, response.Body.String())
	}
}

func TestToolBudgetCommandsRoundTripThroughTheBridge(t *testing.T) {
	api := fixtureAPI(t, 0)
	codexUsed := int64(850)
	api.ToolUsage = toolbudget.Usage{"codex": &codexUsed}
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(`{"cmd":"`+command+`","args":`+args+`}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	type report struct {
		Rows          []toolbudget.Row `json:"rows"`
		AlertsEnabled bool             `json:"alertsEnabled"`
	}
	parse := func(response *httptest.ResponseRecorder) report {
		var value report
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatalf("bad response %d %s", response.Code, response.Body.String())
		}
		return value
	}
	initial := parse(call("tool_budget_list", `{}`))
	if len(initial.Rows) == 0 {
		t.Fatal("expected default profile rows")
	}
	set := parse(call("tool_budget_set", `{"agentId":"codex","budget":1000,"expectedBudget":0}`))
	if !rowBudget(set.Rows, "codex", 1000) {
		t.Fatalf("set budget: %+v", set.Rows)
	}
	stale := call("tool_budget_set", `{"agentId":"codex","budget":2000,"expectedBudget":0}`)
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "其他窗口") {
		t.Fatalf("stale expected budget: %d %s", stale.Code, stale.Body.String())
	}
	unknown := call("tool_budget_set", `{"agentId":"nope","budget":1,"expectedBudget":0}`)
	if unknown.Code != http.StatusBadRequest || !strings.Contains(unknown.Body.String(), "未识别") {
		t.Fatalf("unknown agent: %d %s", unknown.Code, unknown.Body.String())
	}
	store := settings.NewStore(api.SettingsDir)
	if got := store.Load().ToolTokenBudgets["codex"]; got != 1000 {
		t.Fatalf("persisted budget=%d", got)
	}
}

func rowBudget(rows []toolbudget.Row, id string, want int64) bool {
	for _, row := range rows {
		if row.AgentID == id {
			return row.Budget == want
		}
	}
	return false
}

func TestWorkspaceCommandsRoundTripThroughTheBridge(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.WorkspacesPath = filepath.Join(t.TempDir(), "workspaces.v1.json")
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(`{"cmd":"`+command+`","args":`+args+`}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	type list struct {
		Revision uint64 `json:"revision"`
		Items    []struct {
			ID    string `json:"id"`
			Draft struct {
				Name  string   `json:"name"`
				Tools []string `json:"tools"`
			} `json:"draft"`
		} `json:"items"`
	}
	parse := func(response *httptest.ResponseRecorder) list {
		var value list
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatalf("bad response %d %s", response.Code, response.Body.String())
		}
		return value
	}

	catalog := call("workspace_catalog", `{}`)
	var choices struct {
		Tools []struct {
			ID string `json:"id"`
		} `json:"tools"`
		Errors []string `json:"errors"`
	}
	if err := json.Unmarshal(catalog.Body.Bytes(), &choices); err != nil {
		t.Fatal(err)
	}
	if len(choices.Tools) != 26 || len(choices.Errors) != 3 {
		t.Fatalf("catalog tools=%d errors=%d", len(choices.Tools), len(choices.Errors))
	}

	if initial := parse(call("workspaces_list", `{}`)); initial.Revision != 0 || len(initial.Items) != 0 {
		t.Fatalf("initial: %+v", initial)
	}
	saved := parse(call("workspace_save", `{"draft":{"name":"组合","project_id":null,"profile_id":null,"layout_id":null,"tools":["dim","codex"]},"expectedRevision":0}`))
	if saved.Revision != 1 || len(saved.Items) != 1 || saved.Items[0].Draft.Name != "组合" {
		t.Fatalf("save: %+v", saved)
	}
	id := saved.Items[0].ID

	// A project reference cannot be resolved: the project source is not ported yet,
	// so the catalog reports it unavailable and the save must be refused.
	refused := call("workspace_save", `{"draft":{"name":"带项目","project_id":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","profile_id":null,"layout_id":null,"tools":[]},"expectedRevision":1}`)
	if refused.Code != http.StatusBadRequest || !strings.Contains(refused.Body.String(), "引用已失效") {
		t.Fatalf("unresolvable reference accepted: %d %s", refused.Code, refused.Body.String())
	}

	preview := call("workspace_preview", `{"id":"`+id+`","expectedRevision":1}`)
	var view struct {
		Workspace struct {
			ID string `json:"id"`
		} `json:"workspace"`
		Steps []struct {
			Kind      string `json:"kind"`
			Available bool   `json:"available"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &view); err != nil {
		t.Fatalf("preview %d %s", preview.Code, preview.Body.String())
	}
	if view.Workspace.ID != id || len(view.Steps) != 2 {
		t.Fatalf("preview: %+v", view)
	}
	for _, step := range view.Steps {
		if step.Kind != "tool" || !step.Available {
			t.Fatalf("step: %+v", step)
		}
	}

	stale := call("workspace_remove", `{"id":"`+id+`","expectedRevision":0}`)
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "已变化") {
		t.Fatalf("stale remove: %d %s", stale.Code, stale.Body.String())
	}
	removed := parse(call("workspace_remove", `{"id":"`+id+`","expectedRevision":1}`))
	if removed.Revision != 2 || len(removed.Items) != 0 {
		t.Fatalf("remove: %+v", removed)
	}
	if data, err := os.ReadFile(api.WorkspacesPath); err != nil || !strings.Contains(string(data), `"revision": 2`) {
		t.Fatalf("stored file drifted: %v %s", err, data)
	}
}

func TestWorkspaceCommandsRequireAConfiguredStore(t *testing.T) {
	api := fixtureAPI(t, 0)
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader(`{"cmd":"workspaces_list","args":{}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured store must fail: %d %s", response.Code, response.Body.String())
	}
}

func TestWorkbenchBrowserPersistsWorkspaces(t *testing.T) {
	browserCheck := os.Getenv("AGENTISLAND_GO_BROWSER_CHECK")
	if browserCheck == "" {
		t.Skip("run scripts/test-go-desktop.py to include the browser regression")
	}
	api := fixtureAPI(t, 0)
	api.BootRoute = "workspaces"
	api.WorkspacesPath = filepath.Join(t.TempDir(), "workspaces.v1.json")
	server := httptest.NewServer(Handler(api))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", browserCheck, "test-go-desktop-workspaces.mjs")
	cmd.Env = append(os.Environ(),
		"AGENTISLAND_GO_DESKTOP_URL="+server.URL,
		"AGENTISLAND_GO_DESKTOP_WORKSPACES="+api.WorkspacesPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		browserBlocked(t, err, out)
	}
	t.Logf("%s", out)
}

func TestUpdateCommandsEnforceTheSequencedFlow(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.Version = "0.0.438"
	call := func(command string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(`{"cmd":"`+command+`","args":{}}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	type session struct {
		Phase  string  `json:"phase"`
		Reason *string `json:"reason"`
	}
	sessionOf := func(response *httptest.ResponseRecorder) session {
		var value session
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatalf("bad session %d %s", response.Code, response.Body.String())
		}
		return value
	}
	store := settings.NewStore(api.SettingsDir)

	if got := strings.TrimSpace(call("update_current_version").Body.String()); got != `"0.0.438"` {
		t.Fatalf("current version: %s", got)
	}
	if status := sessionOf(call("update_session_status")); status.Phase != "idle" || status.Reason != nil {
		t.Fatalf("initial session: %+v", status)
	}

	// Install and restart stay behind their predecessors.
	install := call("update_install")
	if install.Code != http.StatusBadRequest || !strings.Contains(install.Body.String(), "请先检查") {
		t.Fatalf("install before check: %d %s", install.Code, install.Body.String())
	}
	restart := call("update_restart")
	if restart.Code != http.StatusBadRequest || !strings.Contains(restart.Body.String(), "没有已成功安装") {
		t.Fatalf("restart before install: %d %s", restart.Code, restart.Body.String())
	}

	// A check this build cannot perform must say so, and must not stay checking.
	check := call("update_check")
	if check.Code != http.StatusServiceUnavailable || !strings.Contains(check.Body.String(), "更新服务未接入") {
		t.Fatalf("check: %d %s", check.Code, check.Body.String())
	}
	status := sessionOf(call("update_session_status"))
	if status.Phase != "failed" || status.Reason == nil || *status.Reason != update.NoUpdaterReason {
		t.Fatalf("session after refused check: %+v", status)
	}

	// Skipping needs an update a check actually offered.
	skip := call("update_skip_version")
	if skip.Code != http.StatusBadRequest || !strings.Contains(skip.Body.String(), "可跳过") {
		t.Fatalf("skip without an offer: %d %s", skip.Code, skip.Body.String())
	}
	if store.Load().SkippedUpdateVersion != nil {
		t.Fatal("a refused skip must not persist anything")
	}
	if got := strings.TrimSpace(call("update_skipped_version").Body.String()); got != "null" {
		t.Fatalf("skipped version: %s", got)
	}

	// Drive the ported state machine to Available, then exercise the real persist.
	if err := api.UpdateState.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if err := api.UpdateState.FinishCheck(update.Status{CurrentVersion: "0.0.438", Available: true, Version: updateStr("0.0.439")}); err != nil {
		t.Fatal(err)
	}
	skipped := call("update_skip_version")
	if skipped.Code != http.StatusOK || strings.TrimSpace(skipped.Body.String()) != `"0.0.439"` {
		t.Fatalf("skip: %d %s", skipped.Code, skipped.Body.String())
	}
	if got := store.Load().SkippedUpdateVersion; got == nil || *got != "0.0.439" {
		t.Fatalf("skipped version not persisted: %v", got)
	}
	if got := strings.TrimSpace(call("update_skipped_version").Body.String()); got != `"0.0.439"` {
		t.Fatalf("skipped version read back: %s", got)
	}
	if status = sessionOf(call("update_session_status")); status.Phase != "skipped" {
		t.Fatalf("phase after skip: %+v", status)
	}

	restore := call("update_restore_skipped_version")
	if restore.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", restore.Code, restore.Body.String())
	}
	if store.Load().SkippedUpdateVersion != nil {
		t.Fatal("restore must clear the saved skip")
	}
	if status = sessionOf(call("update_session_status")); status.Phase != "idle" {
		t.Fatalf("phase after restore: %+v", status)
	}
	if got := call("update_dismiss_rejection"); got.Code != http.StatusBadRequest {
		t.Fatalf("dismissing without a refusal: %d", got.Code)
	}
}

func TestUpdateSignatureRefusalBlocksTheNextCheckUntilDismissed(t *testing.T) {
	api := fixtureAPI(t, 0)
	if err := api.UpdateState.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	api.UpdateState.AbortCheck("更新包签名校验失败，已拒绝安装")
	call := func(command string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(`{"cmd":"`+command+`","args":{}}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	check := call("update_check")
	if check.Code != http.StatusBadRequest || !strings.Contains(check.Body.String(), "请先关闭签名校验拒绝说明") {
		t.Fatalf("check while rejected: %d %s", check.Code, check.Body.String())
	}
	dismiss := call("update_dismiss_rejection")
	if dismiss.Code != http.StatusOK {
		t.Fatalf("dismiss: %d %s", dismiss.Code, dismiss.Body.String())
	}
	check = call("update_check")
	if check.Code != http.StatusServiceUnavailable {
		t.Fatalf("check after dismiss: %d %s", check.Code, check.Body.String())
	}
}

func updateStr(value string) *string { return &value }

func TestUpdateCommandsRequireAConfiguredSettingsStore(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.SettingsDir = ""
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader(`{"cmd":"update_skipped_version","args":{}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured settings: %d %s", response.Code, response.Body.String())
	}
}

func TestConnectionCommandsRoundTripThroughTheBridge(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.ConnectionsPath = filepath.Join(t.TempDir(), "connections.v1.json")
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	type snapshot struct {
		Revision uint64 `json:"revision"`
		Items    []struct {
			ID      string `json:"id"`
			BaseURL string `json:"base_url"`
			Name    string `json:"name"`
		} `json:"items"`
	}
	parse := func(response *httptest.ResponseRecorder) snapshot {
		var value snapshot
		if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
			t.Fatalf("bad response %d %s", response.Code, response.Body.String())
		}
		return value
	}

	if initial := parse(call("connections_list", "{}")); initial.Revision != 0 || len(initial.Items) != 0 {
		t.Fatalf("initial: %+v", initial)
	}
	config := "{\"kind\":\"custom_endpoint\",\"name\":\"本地网关\",\"base_url\":\"http://localhost:8080/proxy\",\"credential_ref\":{\"kind\":\"environment\",\"name\":\"FIXTURE_AUTH\"},\"auth\":{\"kind\":\"none\"},\"refresh\":null,\"quota\":null,\"enabled\":true}"
	saved := parse(call("connection_save", "{\"config\":"+config+",\"expectedRevision\":0}"))
	if saved.Revision != 1 || len(saved.Items) != 1 || saved.Items[0].BaseURL != "http://localhost:8080/proxy/" {
		t.Fatalf("save: %+v", saved)
	}
	id := saved.Items[0].ID

	data, err := os.ReadFile(api.ConnectionsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "http://localhost:8080/proxy/") {
		t.Fatalf("normalized url missing: %s", data)
	}

	stale := call("connection_save", "{\"config\":"+config+",\"expectedRevision\":0}")
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "已变化") {
		t.Fatalf("stale revision: %d %s", stale.Code, stale.Body.String())
	}

	plaintext := "{\"kind\":\"magpie\",\"name\":\"远端\",\"base_url\":\"http://remote.test/\",\"credential_ref\":{\"kind\":\"environment\",\"name\":\"FIXTURE_AUTH\"},\"auth\":{\"kind\":\"bearer\"},\"refresh\":null,\"quota\":null,\"enabled\":true}"
	refused := call("connection_save", "{\"config\":"+plaintext+",\"expectedRevision\":1}")
	if refused.Code != http.StatusBadRequest || !strings.Contains(refused.Body.String(), "HTTPS") {
		t.Fatalf("plaintext credential endpoint: %d %s", refused.Code, refused.Body.String())
	}

	// The probe is wired now. This connection declares no quota and no refresh,
	// so the probe says there is nothing to ask. A refusal is still a receipt the
	// page renders: status "error" plus the sentence, not a transport error.
	// The revision is the one the saved snapshot carries: the page sends it, and
	// a stale one is refused before the probe runs.
	probe := call("connection_test", `{"id":"`+id+`","expectedRevision":`+strconv.FormatUint(saved.Revision, 10)+`}`)
	if probe.Code != http.StatusOK {
		t.Fatalf("probe without a declared source: %d %s", probe.Code, probe.Body.String())
	}
	var receipt struct {
		Status string `json:"status"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(probe.Body.Bytes(), &receipt); err != nil {
		t.Fatalf("probe receipt: %v %s", err, probe.Body.String())
	}
	// "Nothing to ask" is not "the probe failed": the interface shows 接口未核实
	// for this one and 读取失败 for a real error, so the two must not collapse.
	if receipt.Status != "unsupported" || !strings.Contains(receipt.Reason, "无可探测内容") {
		t.Fatalf("a connection with nothing to ask: %+v", receipt)
	}

	removed := parse(call("connection_remove", "{\"id\":\""+id+"\",\"expectedRevision\":1}"))
	if removed.Revision != 2 || len(removed.Items) != 0 {
		t.Fatalf("remove: %+v", removed)
	}
	if gone := call("connection_remove", "{\"id\":\""+id+"\",\"expectedRevision\":2}"); gone.Code != http.StatusBadRequest {
		t.Fatalf("removing twice: %d %s", gone.Code, gone.Body.String())
	}
}

func TestConnectionCommandsRequireAConfiguredStore(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.ConnectionsPath = ""
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader("{\"cmd\":\"connections_list\",\"args\":{}}"))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured store: %d %s", response.Code, response.Body.String())
	}
}

func TestRemotePreviewRendersFromSettings(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.SettingsDir = t.TempDir()
	store := settings.NewStore(api.SettingsDir)
	cfg := settings.Default()
	cfg.RemoteKind = "ntfy"
	cfg.RemoteChannels = map[string]settings.ChannelConfig{
		"ntfy": {TopicOrURL: "my-agent-island-topic"},
	}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader("{\"cmd\":\"remote_preview\",\"args\":{\"args\":{\"agentName\":\"Qoder\",\"kind\":\"attention\",\"seconds\":0}}}"))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", response.Code, response.Body.String())
	}
	var preview struct {
		Title          string `json:"title"`
		Body           string `json:"body"`
		RequestSummary string `json:"requestSummary"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	if preview.Title != "Qoder · 等待你确认" {
		t.Fatalf("title: %s", preview.Title)
	}
	if !strings.Contains(preview.RequestSummary, "POST https://ntfy.sh/my-agent-island-topic") {
		t.Fatalf("request: %s", preview.RequestSummary)
	}
	if !strings.Contains(preview.RequestSummary, "X-Title: Qoder%20") {
		t.Fatalf("header must be ASCII encoded: %s", preview.RequestSummary)
	}
	if strings.Contains(response.Body.String(), "\u0026") {
		t.Fatal("HTML escaping differs from serde_json")
	}
}

func TestRemoteCommandsReportInitialState(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.SettingsDir = t.TempDir()
	call := func(command string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":{}}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}

	for _, command := range []string{"remote_recent", "remote_escalations"} {
		response := call(command)
		if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "[]" {
			t.Fatalf("%s: %d %s", command, response.Code, response.Body.String())
		}
	}

	status := call("remote_status")
	if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), "\"kind\":\"ntfy\"") || !strings.Contains(status.Body.String(), "\"credentialStored\":false") {
		t.Fatalf("remote_status: %d %s", status.Code, status.Body.String())
	}
	send := call("remote_send_test")
	if send.Code != http.StatusOK || !strings.Contains(send.Body.String(), "未发：总开关未开") {
		t.Fatalf("remote_send_test: %d %s", send.Code, send.Body.String())
	}
}

func TestLayoutAndWorkspaceJournalCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	api.LayoutRulesPath = filepath.Join(dir, "window-layouts.v1.json")
	api.LayoutJournalPath = filepath.Join(dir, "history.json")
	api.WorkspacesPath = filepath.Join(dir, "workspaces.v1.json")
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}

	if got := call("skills_package_capability", "{}"); got.Code != http.StatusOK {
		t.Fatalf("capability: %d %s", got.Code, got.Body.String())
	}

	// Rules: the default is an empty v1 list, then a CAS remove.
	initial := call("window_layout_rules_list", "{}")
	if initial.Code != http.StatusOK || !strings.Contains(initial.Body.String(), "\"revision\":0") {
		t.Fatalf("rules list: %d %s", initial.Code, initial.Body.String())
	}
	ruleID := "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	ruleData := "{\"schema_version\":1,\"revision\":1,\"items\":[{\"id\":\"" + ruleID + "\",\"name\":\"左右\",\"tools\":[\"claude\",\"codex\"],\"template\":\"side_by_side\",\"gap\":12,\"screen_preference\":\"primary\"}]}"
	if err := os.WriteFile(api.LayoutRulesPath, []byte(ruleData), 0o600); err != nil {
		t.Fatal(err)
	}
	stale := call("window_layout_remove_rule", "{\"id\":\""+ruleID+"\",\"expectedRevision\":0}")
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "已变化") {
		t.Fatalf("stale rule remove: %d %s", stale.Code, stale.Body.String())
	}
	removed := call("window_layout_remove_rule", "{\"id\":\""+ruleID+"\",\"expectedRevision\":1}")
	if removed.Code != http.StatusOK || !strings.Contains(removed.Body.String(), "\"revision\":2") {
		t.Fatalf("rule remove: %d %s", removed.Code, removed.Body.String())
	}

	// History: revision is the SHA-256 of the stored bytes and gates removal.
	history := call("window_layout_history", "{}")
	if history.Code != http.StatusOK || !strings.Contains(history.Body.String(), "\"revision\"") {
		t.Fatalf("history: %d %s", history.Code, history.Body.String())
	}
	recordID := "9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d"
	journalData := "{\"schema_version\":1,\"items\":[{\"id\":\"" + recordID + "\",\"created_ms\":1,\"phase\":\"finished\",\"execution_id\":\"11111111-1111-4111-8111-111111111111\",\"recovery_of\":null,\"slots\":[{\"id\":\"" + ruleID + "\",\"agent_id\":\"claude\",\"before\":{\"x\":0,\"y\":0,\"width\":100,\"height\":100},\"target\":{\"x\":10,\"y\":10,\"width\":90,\"height\":90},\"outcome\":\"applied\"}]}]}"
	if err := os.WriteFile(api.LayoutJournalPath, []byte(journalData), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded := call("window_layout_history", "{}")
	var parsed struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(loaded.Body.Bytes(), &parsed); err != nil || parsed.Revision == "" {
		t.Fatalf("history revision: %s %v", loaded.Body.String(), err)
	}
	staleHistory := call("window_layout_history_remove", "{\"id\":\""+recordID+"\",\"expectedRevision\":\"stale\"}")
	if staleHistory.Code != http.StatusBadRequest || !strings.Contains(staleHistory.Body.String(), "已变化") {
		t.Fatalf("stale history remove: %d %s", staleHistory.Code, staleHistory.Body.String())
	}
	removedHistory := call("window_layout_history_remove", "{\"id\":\""+recordID+"\",\"expectedRevision\":\""+parsed.Revision+"\"}")
	if removedHistory.Code != http.StatusOK || !strings.Contains(removedHistory.Body.String(), "\"items\":[]") {
		t.Fatalf("history remove: %d %s", removedHistory.Code, removedHistory.Body.String())
	}

	// Workspace operations are filtered by workspace id, never by time window.
	other := "c81e728d-1111-4a2b-9c3d-5e6f7a8b9c0d"
	opsData := "{\"schema_version\":1,\"items\":[{\"operation_id\":\"" + recordID + "\",\"workspace_id\":\"" + ruleID + "\",\"workspace_revision\":1,\"profile_id\":\"claude\",\"recovery_of\":null,\"created_ms\":1,\"phase\":\"applied\",\"backup_name\":\"config-1.toml\",\"warning\":false},{\"operation_id\":\"" + other + "\",\"workspace_id\":\"" + other + "\",\"workspace_revision\":1,\"profile_id\":\"claude\",\"recovery_of\":null,\"created_ms\":2,\"phase\":\"pending\",\"backup_name\":null,\"warning\":false}]}"
	if err := os.WriteFile(workspaces.JournalPath(api.WorkspacesPath), []byte(opsData), 0o600); err != nil {
		t.Fatal(err)
	}
	ops := call("workspace_operations", "{\"id\":\""+ruleID+"\"}")
	if ops.Code != http.StatusOK || !strings.Contains(ops.Body.String(), recordID) || strings.Contains(ops.Body.String(), other) {
		t.Fatalf("operations: %d %s", ops.Code, ops.Body.String())
	}
	invalid := call("workspace_operations", "{\"id\":\"nope\"}")
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), "身份无效") {
		t.Fatalf("invalid workspace id: %d %s", invalid.Code, invalid.Body.String())
	}
}

func TestTasksSnapshotCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	api.TasksPath = filepath.Join(dir, "tasks.v1.json")
	call := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\"tasks_snapshot\",\"args\":{}}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}

	empty := call()
	if empty.Code != http.StatusOK || !strings.Contains(empty.Body.String(), "\"schema_version\":1") {
		t.Fatalf("empty snapshot: %d %s", empty.Code, empty.Body.String())
	}

	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "go-core", "tasks", "testdata", "tasks.json"))
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	if err := os.WriteFile(api.TasksPath, golden, 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot := call()
	if snapshot.Code != http.StatusOK || !strings.Contains(snapshot.Body.String(), "整理发布清单") {
		t.Fatalf("snapshot: %d %s", snapshot.Code, snapshot.Body.String())
	}

	if err := os.WriteFile(api.TasksPath, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := call()
	if corrupt.Code != http.StatusBadRequest || !strings.Contains(corrupt.Body.String(), "read_only") {
		t.Fatalf("corrupt: %d %s", corrupt.Code, corrupt.Body.String())
	}
}

func TestTasksAttentionSummaryCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	api.TasksPath = filepath.Join(dir, "tasks.v1.json")
	document := `{
	  "schema_version": 1,
	  "revision": 3,
	  "projects": [],
	  "tasks": [
	    {"id":"t1","title":"等待回答","project_id":null,"source":{"agent_id":"claude","session_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","thread_id":null},"current_run_id":"r1","created_ms":1,"updated_ms":1,"archived_ms":null,"revision":1},
	    {"id":"t2","title":"执行失败","project_id":null,"source":null,"current_run_id":"r2","created_ms":2,"updated_ms":2,"archived_ms":null,"revision":1}
	  ],
	  "runs": [
	    {"source":null,"id":"r1","task_id":"t1","status":"waiting","started_ms":1,"finished_ms":null,"revision":1},
	    {"source":null,"id":"r2","task_id":"t2","status":"failed","started_ms":2,"finished_ms":null,"revision":1}
	  ],
	  "attentions": [
	    {"observed":true,"id":"a1","run_id":"r1","kind":"answer","state":"open","artifact_id":null,"manual_resolution":false}
	  ],
	  "artifacts": [],
	  "event_receipts": []
	}`
	if err := os.WriteFile(api.TasksPath, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader("{\"cmd\":\"tasks_attention_summary\",\"args\":{}}"))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("summary: %d %s", response.Code, response.Body.String())
	}
	var summary struct {
		Revision    uint64 `json:"revision"`
		Total       int    `json:"total"`
		HumanCount  int    `json:"human_count"`
		FailedCount int    `json:"failed_count"`
		First       *struct {
			TaskID string `json:"task_id"`
			Label  string `json:"label"`
			Target *struct {
				BundleID string `json:"bundleId"`
			} `json:"target"`
		} `json:"first"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Revision != 3 || summary.Total != 2 || summary.FailedCount != 1 || summary.HumanCount != 1 {
		t.Fatalf("summary: %+v", summary)
	}
	if summary.First == nil || summary.First.TaskID != "t1" || summary.First.Label != "待回答" {
		t.Fatalf("first: %+v", summary.First)
	}
	if summary.First.Target == nil || summary.First.Target.BundleID != "com.anthropic.claudefordesktop" {
		t.Fatalf("target: %+v", summary.First.Target)
	}
}

func TestTaskArtifactContentReadsVerifiedLocalBody(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	api.TasksPath = filepath.Join(dir, "tasks.v1.json")
	body := "本地产出正文\n第二行\n"
	sum := sha256.Sum256([]byte(body))
	digest := hex.EncodeToString(sum[:])
	document := fmt.Sprintf(`{"schema_version":1,"revision":2,"projects":[],"tasks":[{"id":"t1","title":"任务","project_id":null,"source":null,"current_run_id":"r1","created_ms":1,"updated_ms":1,"archived_ms":null,"revision":1}],"runs":[{"id":"r1","task_id":"t1","status":"ready","started_ms":1,"finished_ms":null,"revision":1}],"attentions":[],"artifacts":[{"id":"a1","run_id":"r1","title":"产出","revision":1,"kind":"result_review","local_content":{"sha256":"%s","bytes":%d}}],"event_receipts":[]}`, digest, len(body))
	if err := os.WriteFile(api.TasksPath, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	blobDir := filepath.Join(dir, "task-artifact-content")
	if err := os.Mkdir(blobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	blobPath := filepath.Join(blobDir, digest+".blob")
	if err := os.WriteFile(blobPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	call := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\"task_artifact_content\",\"args\":{\"id\":\"t1\",\"runId\":\"r1\",\"artifactId\":\"a1\",\"expectedRevision\":2}}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	content := call()
	if content.Code != http.StatusOK || !strings.Contains(content.Body.String(), "第二行") || !strings.Contains(content.Body.String(), "\"available\":true") {
		t.Fatalf("content: %d %s", content.Code, content.Body.String())
	}
	if err := os.WriteFile(blobPath, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	corrupt := call()
	if corrupt.Code != http.StatusBadRequest || !strings.Contains(corrupt.Body.String(), "完整性校验失败") {
		t.Fatalf("corrupt blob: %d %s", corrupt.Code, corrupt.Body.String())
	}
	if err := os.WriteFile(blobPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	// A source-event artifact has no local body: say so rather than returning an empty one.
	eventDocument := strings.Replace(document,
		fmt.Sprintf("\"local_content\":{\"sha256\":\"%s\",\"bytes\":%d}", digest, len(body)),
		fmt.Sprintf("\"event_ref\":\"%s\"", strings.Repeat("c", 64)), 1)
	if err := os.WriteFile(api.TasksPath, []byte(eventDocument), 0o600); err != nil {
		t.Fatal(err)
	}
	event := call()
	if event.Code != http.StatusServiceUnavailable || !strings.Contains(event.Body.String(), "来源事件") {
		t.Fatalf("source event: %d %s", event.Code, event.Body.String())
	}

	const soft = 64 * 1024
	const hard = 256 * 1024
	prefix := strings.Repeat("x", soft-1)
	for _, test := range []struct {
		name, body, want, notice string
		createBlob               bool
	}{
		{"soft boundary", prefix + "x", prefix + "x", "只读查看", true},
		{"UTF-8 boundary", prefix + "字", prefix, "已截取", true},
		{"hard boundary", strings.Repeat("x", hard), prefix + "x", "已截取", true},
		{"above hard limit", strings.Repeat("x", hard+1), "", "超过 256 KiB", false},
		{"private suffix", prefix + "字\n" + "api_" + "key=synthetic-fixture", "", "私密输入", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			sum := sha256.Sum256([]byte(test.body))
			fixtureDigest := hex.EncodeToString(sum[:])
			fixture := strings.Replace(document,
				fmt.Sprintf("\"sha256\":\"%s\",\"bytes\":%d", digest, len(body)),
				fmt.Sprintf("\"sha256\":\"%s\",\"bytes\":%d", fixtureDigest, len(test.body)), 1)
			if err := os.WriteFile(api.TasksPath, []byte(fixture), 0o600); err != nil {
				t.Fatal(err)
			}
			if test.createBlob {
				if err := os.WriteFile(filepath.Join(blobDir, fixtureDigest+".blob"), []byte(test.body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			response := call()
			if response.Code != http.StatusOK {
				t.Fatalf("preview status = %d, want 200", response.Code)
			}
			var result struct {
				Available bool
				Text      *string
				Notice    string
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(result.Notice, test.notice) {
				t.Fatalf("notice = %q, want %q", result.Notice, test.notice)
			}
			if test.want == "" {
				if result.Available || result.Text != nil {
					t.Fatal("refused preview returned text")
				}
			} else if !result.Available || result.Text == nil || *result.Text != test.want {
				t.Fatal("preview did not return the expected UTF-8 prefix")
			}
		})
	}
}

func TestTaskArtifactContentReadsExactCodexEvent(t *testing.T) {
	const oldThread = "11111111-2222-4333-8444-555555555555"
	const newThread = "22222222-2222-4333-8444-555555555555"
	const result = `{"payload":{"type":"task_complete","turn_id":"turn-1","last_agent_message":"旧结果 <b>仅文本</b>"},"type":"event_msg"}`
	const resultRef = "894cd1c8a4c264fb912207c62237f6fc769036d9959878b6b58ffad34d775982"
	const question = `{"type":"response_item","payload":{"name":"request_user_input","call_id":"call-1","type":"function_call","arguments":"{\"questions\":[{\"question\":\"要继续吗？\",\"options\":[{\"label\":\"继续\",\"description\":\"保留现有方案\"}]}]}"}}`
	const questionRef = "03f17b0097341706cce1f0e5a3ad2548e966758ff4ae0bf54c8acba9bfa553cd"
	const privatePayload = `{"arguments":"{\"questions\":[{\"question\":\"隐藏问题\",\"isSecret\":false,\"is_secret\":true}]}","call_id":"call-2","name":"request_user_input","type":"function_call"}`
	privateHash := sha256.Sum256([]byte(privatePayload))
	privateLine := `{"type":"response_item","payload":` + privatePayload + `}`
	for _, test := range []struct {
		name, kind, event, ref, want, notice string
		missing, lateEdit, stale, symlink    bool
	}{
		{name: "historical result", kind: "result_review", event: result, ref: resultRef, want: "旧结果 <b>仅文本</b>"},
		{name: "structured question", kind: "answer", event: question, ref: questionRef, want: "要继续吗？\n• 继续 — 保留现有方案"},
		{name: "rewritten event", kind: "result_review", event: strings.Replace(result, "旧结果", "替代内容", 1), ref: resultRef, notice: "对应版本未在可读范围"},
		{name: "moved out of tail", kind: "result_review", event: result + "\n" + strings.Repeat("x", 256*1024), ref: resultRef, notice: "对应版本未在可读范围"},
		{name: "wrong event kind", kind: "answer", event: result, ref: resultRef, notice: "对应版本未在可读范围"},
		{name: "private flag", kind: "answer", event: privateLine, ref: hex.EncodeToString(privateHash[:]), notice: "涉及私密输入"},
		{name: "no other session fallback", kind: "result_review", event: result, ref: resultRef, notice: "来源文件未找到", missing: true},
		{name: "no symlink reads", kind: "result_review", event: result, ref: resultRef, notice: "来源文件未找到", symlink: true},
		{name: "stale request", kind: "result_review", event: result, ref: resultRef, notice: "任务已更新", stale: true},
		{name: "revision changed while reading", kind: "result_review", event: result, ref: resultRef, notice: "任务已更新", lateEdit: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := fixtureAPI(t, 0)
			dir := t.TempDir()
			api.TasksPath, api.SourceCodexHome = filepath.Join(dir, "tasks.v1.json"), filepath.Join(dir, "codex")
			sessions := filepath.Join(api.SourceCodexHome, "sessions", "2026", "12", "03")
			if err := os.MkdirAll(sessions, 0o700); err != nil {
				t.Fatal(err)
			}
			transcript := func(thread, event string) []byte {
				return []byte(fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q}}`+"\n%s\n", thread, event))
			}
			oldPath := filepath.Join(sessions, "rollout-"+oldThread+".jsonl")
			newPath := filepath.Join(sessions, "rollout-"+newThread+".jsonl")
			if err := os.WriteFile(newPath, transcript(newThread, result), 0o600); err != nil {
				t.Fatal(err)
			}
			switch {
			case test.missing:
			case test.symlink:
				outside := filepath.Join(dir, "outside.jsonl")
				if err := os.WriteFile(outside, transcript(oldThread, test.event), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, oldPath); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(oldPath, transcript(oldThread, test.event), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			source := func(path, thread string) *tasks.Source {
				sum := sha256.Sum256([]byte(path))
				return &tasks.Source{AgentID: "codex", SessionID: hex.EncodeToString(sum[:]), ThreadID: &thread}
			}
			latestRun := "r2"
			oldSource, newSource := source(oldPath, oldThread), source(newPath, newThread)
			data := tasks.Default()
			data.Revision = 2
			data.Tasks = []tasks.Task{{ID: "t1", Title: "任务", Source: newSource, CurrentRunID: &latestRun, CreatedMS: 1, UpdatedMS: 2, Revision: 2}}
			data.Runs = []tasks.Run{
				{ID: "r1", TaskID: "t1", Source: oldSource, Status: "ready", StartedMS: 1, Revision: 1},
				{ID: latestRun, TaskID: "t1", Source: newSource, Status: "running", StartedMS: 2, Revision: 1},
			}
			data.Artifacts = []tasks.Artifact{{ID: "a1", RunID: "r1", Title: "来源产出", Revision: 1, Kind: test.kind, EventRef: &test.ref}}
			save := func() {
				document, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(api.TasksPath, document, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			save()
			if test.lateEdit {
				api.Now = func() time.Time { data.Revision++; save(); return time.UnixMilli(3) }
			}
			revision := uint64(2)
			if test.stale {
				revision--
			}
			response := layoutCall(api, "task_artifact_content", fmt.Sprintf(`{"id":"t1","runId":"r1","artifactId":"a1","expectedRevision":%d}`, revision))
			if test.stale || test.lateEdit {
				if response.Code == http.StatusOK || !strings.Contains(response.Body.String(), test.notice) || strings.Contains(response.Body.String(), "旧结果") {
					t.Fatalf("obsolete response was not refused: %d", response.Code)
				}
				return
			}
			if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("source preview status or cache policy is wrong: %d, %q", response.Code, response.Header().Get("Cache-Control"))
			}
			var content tasks.Content
			if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil {
				t.Fatal(err)
			}
			if test.want != "" {
				if !content.Available || content.Text == nil || *content.Text != test.want {
					t.Fatalf("wrong source content: %s", content.Notice)
				}
			} else if content.Available || content.Text != nil || !strings.Contains(content.Notice, test.notice) {
				t.Fatalf("unexpected unavailable outcome: %s", content.Notice)
			}
		})
	}
}

func TestTaskArtifactContentReadsExactClaudeEvent(t *testing.T) {
	const session = "11111111-2222-4333-8444-555555555555"
	const uuid = "123e4567-e89b-12d3-a456-426614174000"
	const resultRef = "7a6a6af4fb40937c0ac6b7b08865ada944960cad230976c81167fd66f7669f3a"
	fields := func() map[string]any {
		return map[string]any{"type": "assistant", "isSidechain": false, "uuid": uuid, "sessionId": session}
	}
	digest := func(value any) string {
		t.Helper()
		payload, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(payload)
		return hex.EncodeToString(sum[:])
	}
	plan := map[string]any{"type": "tool_use", "id": "plan-1", "name": "ExitPlanMode", "input": map[string]any{"plan": "原内联方案"}}
	later := map[string]any{"type": "tool_use", "id": "plan-2", "name": "ExitPlanMode", "input": map[string]any{"plan": "之后的方案"}}
	question := map[string]any{"type": "tool_use", "id": "question-1", "name": "AskUserQuestion", "input": map[string]any{
		"questions": []any{map[string]any{"question": "选择内容", "multiSelect": true, "options": []any{map[string]any{"label": "甲", "description": "说明"}}}},
	}}
	result := func(doc map[string]any, block map[string]any, stop string) map[string]any {
		doc["message"] = map[string]any{"role": "assistant", "stop_reason": stop, "content": []any{block}}
		return doc
	}
	textBlock := func(text string) map[string]any { return map[string]any{"type": "text", "text": text} }
	toolRecord := func(blocks ...any) map[string]any {
		doc := fields()
		doc["message"] = map[string]any{"role": "assistant", "content": blocks}
		return doc
	}
	privateDoc := fields()
	privateDoc["isSecret"], privateDoc["is_secret"] = false, true
	sidechain := fields()
	sidechain["isSidechain"] = true
	otherSession := fields()
	otherSession["sessionId"] = "22222222-2222-4333-8444-555555555555"
	privateBlock := textBlock("阻止展示")
	privateBlock["is_secret"] = "unknown"
	privatePart := result(fields(), privateBlock, "end_turn")
	for _, test := range []struct {
		name, kind, ref, want, notice string
		doc                           map[string]any
		pathOnlyPlan                  bool
	}{
		{name: "frozen Rust result reference", kind: "result_review", ref: resultRef, want: "done", doc: result(fields(), textBlock("done"), "end_turn")},
		{name: "inline historical plan", kind: "plan_approval", ref: digest(plan), want: "原内联方案", doc: toolRecord(later, plan)},
		{name: "question options", kind: "answer", ref: digest(question), want: "选择内容\n可多选\n• 甲 — 说明", doc: toolRecord(question)},
		{name: "document private flag", kind: "result_review", ref: resultRef, notice: "涉及私密输入", doc: result(privateDoc, textBlock("done"), "end_turn")},
		{name: "text block private flag", kind: "result_review", ref: digest([]any{uuid, privatePart["message"]}), notice: "涉及私密输入", doc: privatePart},
		{name: "sidechain result", kind: "result_review", ref: resultRef, notice: "对应版本未在可读范围", doc: result(sidechain, textBlock("done"), "end_turn")},
		{name: "other session record", kind: "result_review", ref: resultRef, notice: "对应版本未在可读范围", doc: result(otherSession, textBlock("done"), "end_turn")},
		{name: "same message rewritten", kind: "result_review", ref: resultRef, notice: "对应版本未在可读范围", doc: result(fields(), textBlock("改写"), "end_turn")},
		{name: "plan file path only", kind: "plan_approval", notice: "对应版本未在可读范围", pathOnlyPlan: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := fixtureAPI(t, 0)
			dir := t.TempDir()
			api.TasksPath, api.SourceClaudeHome = filepath.Join(dir, "tasks.v1.json"), filepath.Join(dir, "claude")
			projects := filepath.Join(api.SourceClaudeHome, "projects", "fixture")
			if err := os.MkdirAll(projects, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(projects, session+".jsonl")
			if test.pathOnlyPlan {
				outside := filepath.Join(dir, "outside.plan")
				if err := os.WriteFile(outside, []byte("文件路径不授予方案访问"), 0o600); err != nil {
					t.Fatal(err)
				}
				tool := map[string]any{"type": "tool_use", "id": "path-plan", "name": "ExitPlanMode", "input": map[string]any{"planFilePath": outside}}
				test.doc, test.ref = toolRecord(tool), digest(tool)
			}
			line, err := json.Marshal(test.doc)
			if err != nil {
				t.Fatal(err)
			}
			header := `{"type":"user","uuid":"22222222-2222-4333-8444-555555555555","sessionId":"` + session + `","isSidechain":false}`
			if err := os.WriteFile(path, []byte(header+"\n"+string(line)+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			run := "r1"
			pathHash := sha256.Sum256([]byte(path))
			source := &tasks.Source{AgentID: "claude", SessionID: hex.EncodeToString(pathHash[:])}
			data := tasks.Default()
			data.Revision = 2
			data.Tasks = []tasks.Task{{ID: "t1", Title: "任务", CurrentRunID: &run, CreatedMS: 1, UpdatedMS: 1, Revision: 1}}
			data.Runs = []tasks.Run{{ID: run, TaskID: "t1", Source: source, Status: "ready", StartedMS: 1, Revision: 1}}
			data.Artifacts = []tasks.Artifact{{ID: "a1", RunID: run, Title: "来源产出", Revision: 1, Kind: test.kind, EventRef: &test.ref}}
			payload, err := json.Marshal(data)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(api.TasksPath, payload, 0o600); err != nil {
				t.Fatal(err)
			}
			response := layoutCall(api, "task_artifact_content", `{"id":"t1","runId":"r1","artifactId":"a1","expectedRevision":2}`)
			if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("Claude preview response: %d %s", response.Code, response.Body.String())
			}
			var content tasks.Content
			if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil {
				t.Fatal(err)
			}
			if test.want != "" {
				if !content.Available || content.Text == nil || *content.Text != test.want {
					t.Fatalf("wrong Claude source content: %s", content.Notice)
				}
			} else if content.Available || content.Text != nil || !strings.Contains(content.Notice, test.notice) {
				t.Fatalf("unexpected Claude source outcome: %s", content.Notice)
			}
		})
	}
}

func TestTaskArtifactExportSavesOnlyVerifiedLocalBodies(t *testing.T) {
	const limit = 10 * 1024 * 1024
	for _, test := range []struct {
		name, body, problem                               string
		stale, foreignRun, sourceEvent, corrupt, omitBlob bool
	}{
		{name: "exact limit", body: strings.Repeat("x", limit-3) + "字"},
		{name: "above limit before blob access", body: strings.Repeat("x", limit+1), problem: "超过 10 MiB", omitBlob: true},
		{name: "private suffix", body: strings.Repeat("x", 64*1024) + "\n" + "api_" + "key=synthetic-fixture", problem: "涉及私密输入"},
		{name: "invalid UTF-8", body: string([]byte{0xff}), problem: "格式无效"},
		{name: "digest mismatch", body: "abc", problem: "完整性校验失败", corrupt: true},
		{name: "stale revision", body: "正文", problem: "任务已更新", stale: true},
		{name: "foreign run", body: "正文", problem: "不属于所选任务", foreignRun: true},
		{name: "source event", problem: "来源事件产出", sourceEvent: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := fixtureAPI(t, 0)
			dir := t.TempDir()
			api.TasksPath, api.ExportDir = filepath.Join(dir, "tasks.v1.json"), filepath.Join(dir, "exports")
			data := tasks.Default()
			data.Revision = 2
			runID := "r1"
			data.Tasks = []tasks.Task{{ID: "t1", Title: "任务", CurrentRunID: &runID, CreatedMS: 1, UpdatedMS: 1, Revision: 1}}
			data.Runs = []tasks.Run{{ID: runID, TaskID: "t1", Status: "ready", StartedMS: 1, Revision: 1}}
			artifact := tasks.Artifact{ID: "a1", RunID: runID, Title: "产出", Revision: 1, Kind: "result_review"}
			if test.sourceEvent {
				ref := strings.Repeat("c", 64)
				artifact.EventRef = &ref
			} else {
				sum := sha256.Sum256([]byte(test.body))
				digest := hex.EncodeToString(sum[:])
				artifact.LocalContent = &tasks.LocalArtifactContentRef{SHA256: digest, Bytes: int64(len(test.body))}
				if !test.omitBlob {
					blobDir := filepath.Join(dir, "task-artifact-content")
					if err := os.Mkdir(blobDir, 0o700); err != nil {
						t.Fatal(err)
					}
					body := test.body
					if test.corrupt {
						body = "xyz"
					}
					if err := os.WriteFile(filepath.Join(blobDir, digest+".blob"), []byte(body), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			data.Artifacts = []tasks.Artifact{artifact}
			document, err := json.Marshal(data)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(api.TasksPath, document, 0o600); err != nil {
				t.Fatal(err)
			}
			revision := data.Revision
			requestedRun := runID
			if test.stale {
				revision--
			}
			if test.foreignRun {
				requestedRun = "r2"
			}
			response := layoutCall(api, "task_artifact_export", fmt.Sprintf("{\"id\":\"t1\",\"runId\":%q,\"artifactId\":\"a1\",\"expectedRevision\":%d}", requestedRun, revision))
			if test.problem != "" {
				if response.Code == http.StatusOK || !strings.Contains(response.Body.String(), test.problem) {
					t.Fatalf("export rejection: %d %s, want %q", response.Code, response.Body.String(), test.problem)
				}
				if _, err := os.Stat(api.ExportDir); !os.IsNotExist(err) {
					t.Fatalf("refused request created an export directory: %v", err)
				}
				return
			}
			if response.Code != http.StatusOK {
				t.Fatalf("export: %d %s", response.Code, response.Body.String())
			}
			var exported string
			if err := json.Unmarshal(response.Body.Bytes(), &exported); err != nil {
				t.Fatal(err)
			}
			if filepath.Dir(exported) != api.ExportDir || filepath.Ext(exported) != ".txt" {
				t.Fatalf("unexpected receipt path: %q", exported)
			}
			got, err := os.ReadFile(exported)
			if err != nil || string(got) != test.body {
				t.Fatalf("export did not preserve exact bytes: read %d bytes, err %v", len(got), err)
			}
			entries, err := os.ReadDir(api.ExportDir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("export left staged files: %v, %v", entries, err)
			}
			after, err := os.ReadFile(api.TasksPath)
			if err != nil || string(after) != string(document) {
				t.Fatalf("export changed the task document: %v", err)
			}
		})
	}
}

func TestTaskArtifactCompareReadsBothLocalVersions(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	api.TasksPath = filepath.Join(dir, "tasks.v1.json")
	fromBody, toBody := "alpha\nbeta\n", "alpha\nBETA\ngamma\n"
	fromSum := sha256.Sum256([]byte(fromBody))
	toSum := sha256.Sum256([]byte(toBody))
	fromDigest, toDigest := hex.EncodeToString(fromSum[:]), hex.EncodeToString(toSum[:])
	document := fmt.Sprintf(`{"schema_version":1,"revision":5,"projects":[],"tasks":[{"id":"t1","title":"任务","project_id":null,"source":null,"current_run_id":"r1","created_ms":1,"updated_ms":1,"archived_ms":null,"revision":1}],"runs":[{"id":"r1","task_id":"t1","status":"ready","started_ms":1,"finished_ms":null,"revision":1}],"attentions":[],"artifacts":[{"id":"logical-1","logical_id":"logical-1","run_id":"r1","title":"初稿","revision":1,"kind":"result_review","local_content":{"sha256":"%s","bytes":%d}},{"id":"entry-2","logical_id":"logical-1","run_id":"r1","title":"终稿","revision":2,"kind":"result_review","local_content":{"sha256":"%s","bytes":%d}}],"event_receipts":[]}`, fromDigest, len(fromBody), toDigest, len(toBody))
	if err := os.WriteFile(api.TasksPath, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	blobDir := filepath.Join(dir, "task-artifact-content")
	if err := os.Mkdir(blobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for digest, body := range map[string]string{fromDigest: fromBody, toDigest: toBody} {
		if err := os.WriteFile(filepath.Join(blobDir, digest+".blob"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	request := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader("{\"cmd\":\"task_artifact_compare\",\"args\":{\"id\":\"t1\",\"fromArtifactId\":\"logical-1\",\"toArtifactId\":\"entry-2\",\"expectedRevision\":5}}"))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("compare: %d %s", response.Code, response.Body.String())
	}
	var result struct {
		FromRevision uint64 `json:"fromRevision"`
		ToRevision   uint64 `json:"toRevision"`
		TitleFrom    string `json:"titleFrom"`
		TitleTo      string `json:"titleTo"`
		TitleChanged bool   `json:"titleChanged"`
		CrossRun     bool   `json:"crossRun"`
		ContentDiff  string `json:"contentDiff"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.FromRevision != 1 || result.ToRevision != 2 || result.TitleFrom != "初稿" || result.TitleTo != "终稿" || !result.TitleChanged {
		t.Fatalf("metadata: %+v", result)
	}
	if result.CrossRun || !strings.Contains(result.ContentDiff, "-beta\n+BETA\n+gamma\n") {
		t.Fatalf("diff: %q", result.ContentDiff)
	}
	// A stale revision must be refused after both bodies have been read.
	stale := httptest.NewRequest(http.MethodPost, "/api/invoke",
		strings.NewReader("{\"cmd\":\"task_artifact_compare\",\"args\":{\"id\":\"t1\",\"fromArtifactId\":\"logical-1\",\"toArtifactId\":\"entry-2\",\"expectedRevision\":4}}"))
	stale.Header.Set("Content-Type", "application/json")
	staleResponse := httptest.NewRecorder()
	Handler(api).ServeHTTP(staleResponse, stale)
	if staleResponse.Code != http.StatusBadRequest || !strings.Contains(staleResponse.Body.String(), "任务已更新") {
		t.Fatalf("stale compare: %d %s", staleResponse.Code, staleResponse.Body.String())
	}
}

func TestProviderCapabilitiesCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	codex := filepath.Join(home, ".codex")
	for _, sub := range []string{".codex/skills/sample", ".claude/skills/linked"} {
		if err := os.MkdirAll(filepath.Join(home, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(codex, "skills/sample/SKILL.md"), []byte("private skill content"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := "[mcp_servers.fixture]\ncommand='private-command'\n[mcp_servers.fixture.env]\nTOKEN='private-value'\n[mcp_servers.disabled_one]\nurl='https://example.invalid/mcp'\nenabled=false\n"
	if err := os.WriteFile(filepath.Join(codex, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	call := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\"provider_capabilities\",\"args\":{}}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	unconfigured := call()
	if unconfigured.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured: %d %s", unconfigured.Code, unconfigured.Body.String())
	}
	api.CodexHome = codex
	api.AgentHome = home
	inventory := call()
	if inventory.Code != http.StatusOK {
		t.Fatalf("inventory: %d %s", inventory.Code, inventory.Body.String())
	}
	if !strings.Contains(inventory.Body.String(), "\"已配置 · 未验证连接\"") || !strings.Contains(inventory.Body.String(), "\"配置为禁用\"") {
		t.Fatalf("status missing: %s", inventory.Body.String())
	}
	for _, forbidden := range []string{"private-command", "private-value", "private skill content", "TOKEN", "example.invalid"} {
		if strings.Contains(inventory.Body.String(), forbidden) {
			t.Fatalf("payload leaked: %s", forbidden)
		}
	}
}

func TestProviderListCommandsRoundTrip(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	profiles := `[{"id":"p","name":"P","model":"model-x","provider_id":"p","provider_name":"P","base_url":"https://example.invalid/v1","env_key":"KEY","wire_api":"responses"}]`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(profiles), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "backups"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"config-2000.toml": "a", "config-1000.toml": "bb", "notes.txt": "x"} {
		if err := os.WriteFile(filepath.Join(dir, "backups", name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(command string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":{}}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	unconfigured := call("provider_list_profiles")
	if unconfigured.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured: %d %s", unconfigured.Code, unconfigured.Body.String())
	}
	api.ProviderDir = dir
	list := call("provider_list_profiles")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), "\"model-x\"") || !strings.Contains(list.Body.String(), "\"wire_api\"") {
		t.Fatalf("profiles: %d %s", list.Code, list.Body.String())
	}
	backups := call("provider_list_backups")
	if backups.Code != http.StatusOK || !strings.Contains(backups.Body.String(), "\"config-2000.toml\"") || strings.Contains(backups.Body.String(), "notes.txt") {
		t.Fatalf("backups: %d %s", backups.Code, backups.Body.String())
	}
	// A credential-shaped model is refused instead of listed.
	invalidProfile := `[{"id":"p","name":"P","model":"` + "sk-" + "abcdefghijklmnop" + `,","provider_id":"p","provider_name":"P","base_url":"https://example.invalid/v1","env_key":"KEY","wire_api":"responses"}]`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(invalidProfile), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := call("provider_list_profiles")
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "模型标识") {
		t.Fatalf("invalid profile: %d %s", bad.Code, bad.Body.String())
	}
}

func TestProviderStatusCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	codex := filepath.Join(dir, "codex")
	if err := os.MkdirAll(codex, 0o700); err != nil {
		t.Fatal(err)
	}
	call := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\"provider_status\",\"args\":{}}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	unconfigured := call()
	if unconfigured.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured: %d %s", unconfigured.Code, unconfigured.Body.String())
	}
	config := "model = \"gpt-4o-mini\"\n"
	config += "model_provider = \"openrouter\"\n"
	config += "[model_providers.openrouter]\n"
	config += "name = \"OpenRouter\"\n"
	config += "base_url = \"https://openrouter.ai/api/v1\"\n"
	config += "env_key = \"OPENROUTER_API_KEY\"\n"
	config += "wire_api = \"responses\"\n"
	if err := os.WriteFile(filepath.Join(codex, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	profiles := `[{"id":"openrouter","name":"OpenRouter","model":"gpt-4o-mini","provider_id":"openrouter","provider_name":"OpenRouter","base_url":"https://openrouter.ai/api/v1","env_key":"OPENROUTER_API_KEY","wire_api":"responses"}]`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(profiles), 0o600); err != nil {
		t.Fatal(err)
	}
	api.ProviderDir = dir
	api.CodexHome = codex
	status := call()
	if status.Code != http.StatusOK {
		t.Fatalf("status: %d %s", status.Code, status.Body.String())
	}
	var parsed struct {
		Installed       bool   `json:"installed"`
		ActiveProfileID string `json:"active_profile_id"`
		ProfileCount    int    `json:"profile_count"`
		ConfiguredModel string `json:"configured_model"`
		Revision        string `json:"revision"`
		Drifted         bool   `json:"drifted"`
		CaptureNotice   string `json:"capture_notice"`
		Limitations     string `json:"limitations"`
	}
	if err := json.Unmarshal(status.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if !parsed.Installed || parsed.ActiveProfileID != "openrouter" || parsed.ProfileCount != 1 || parsed.ConfiguredModel != "gpt-4o-mini" {
		t.Fatalf("status: %+v", parsed)
	}
	if parsed.Revision == "" || parsed.Drifted || parsed.CaptureNotice != "" {
		t.Fatalf("revision/drift/capture: %+v", parsed)
	}
	if !strings.Contains(parsed.Limitations, "API key 不由本应用保存") {
		t.Fatalf("limitations missing: %q", parsed.Limitations)
	}
}

func TestProviderReadModelsCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	codex := filepath.Join(dir, "codex")
	if err := os.MkdirAll(codex, 0o700); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer fixture-secret" {
			t.Errorf("authorization: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"object":"list","data":[{"object":"model","id":"zeta"},{"object":"model","id":"alpha"}]}`)
	}))
	defer server.Close()
	profile := fmt.Sprintf(`{"id":"p","name":"P","model":"m","provider_id":"p","provider_name":"P","base_url":"%s/v1","env_key":"FIXTURE_KEY","wire_api":"responses"}`, server.URL)
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte("["+profile+"]"), 0o600); err != nil {
		t.Fatal(err)
	}
	api.ProviderDir = dir
	api.CodexHome = codex
	t.Setenv("FIXTURE_KEY", "fixture-secret")
	call := func(args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\"provider_read_models\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	good := call(`{"id":"p","expectedProfile":` + profile + `}`)
	if good.Code != http.StatusOK {
		t.Fatalf("read: %d %s", good.Code, good.Body.String())
	}
	var list struct {
		Models    []string `json:"models"`
		Total     int      `json:"total"`
		Truncated bool     `json:"truncated"`
	}
	if err := json.Unmarshal(good.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Models) != 2 || list.Models[0] != "alpha" || list.Models[1] != "zeta" || list.Total != 2 || list.Truncated {
		t.Fatalf("models: %+v", list)
	}
	// A stale expectation invalidates the read instead of reading a different tier.
	stale := strings.Replace(profile, `"model":"m"`, `"model":"other"`, 1)
	bad := call(`{"id":"p","expectedProfile":` + stale + `}`)
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "target_invalidated") {
		t.Fatalf("stale profile: %d %s", bad.Code, bad.Body.String())
	}
}

func TestProviderMutationCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	profile := `{"id":"p","name":"P","model":"m","provider_id":"p","provider_name":"P","base_url":"https://example.invalid/v1","env_key":"K","wire_api":"responses"}`
	if got := call("provider_save_profile", profile); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured save: %d", got.Code)
	}
	api.ProviderDir = dir
	saved := call("provider_save_profile", profile)
	if saved.Code != http.StatusOK || !strings.Contains(saved.Body.String(), `"id":"p"`) {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	list := call("provider_list_profiles", "{}")
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"id":"p"`) {
		t.Fatalf("list after save: %d %s", list.Code, list.Body.String())
	}
	deleted := call("provider_delete_profile", `{"id":"p"}`)
	if deleted.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", deleted.Code, deleted.Body.String())
	}
	after := call("provider_list_profiles", "{}")
	if after.Code != http.StatusOK || strings.Contains(after.Body.String(), `"id":"p"`) {
		t.Fatalf("list after delete: %d %s", after.Code, after.Body.String())
	}
	legacy := strings.Replace(profile, `"wire_api":"responses"`, `"wire_api":"chat"`, 1)
	if got := call("provider_save_profile", legacy); got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "Responses") {
		t.Fatalf("legacy tier: %d %s", got.Code, got.Body.String())
	}
}

func TestProviderRestoreCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	codex := filepath.Join(dir, "codex")
	backups := filepath.Join(dir, "providers", "backups")
	for _, path := range []string{codex, backups} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CODEX_HOME", codex)
	target := filepath.Join(codex, "config.toml")
	current := "model = " + `"current"` + "\n"
	backup := "model = " + `"restored"` + "\n"
	if err := os.WriteFile(target, []byte(current), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backups, "config-1.toml"), []byte(backup), 0o600); err != nil {
		t.Fatal(err)
	}
	api.ProviderDir = filepath.Join(dir, "providers")
	api.CodexHome = codex
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	stale := call("provider_restore_backup", `{"name":"config-1.toml","revision":"stale","backup_revision":"stale"}`)
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "已变化") {
		t.Fatalf("stale restore: %d %s", stale.Code, stale.Body.String())
	}
	checksum := func(text string) string {
		sum := sha256.Sum256([]byte(text))
		return hex.EncodeToString(sum[:])
	}
	good := call("provider_restore_backup", `{"name":"config-1.toml","revision":"`+checksum(current)+`","backup_revision":"`+checksum(backup)+`"}`)
	if good.Code != http.StatusOK || !strings.Contains(good.Body.String(), "backup_name") {
		t.Fatalf("restore: %d %s", good.Code, good.Body.String())
	}
	restored, err := os.ReadFile(target)
	if err != nil || string(restored) != backup {
		t.Fatalf("restored config: %q %v", restored, err)
	}
	if got := call("provider_keep_current", "{}"); got.Code != http.StatusOK {
		t.Fatalf("keep current: %d %s", got.Code, got.Body.String())
	}
}

func TestProviderImportCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	seed := `[{"id":"existing","name":"Existing","model":"m0","provider_id":"p0","provider_name":"P0","base_url":"http://127.0.0.1:1/v1","env_key":"K","wire_api":"responses"}]`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	api.ProviderDir = dir
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	bundle := `{"schema_version":1,"profiles":[{"id":"fresh","name":"Fresh","model":"gpt-4o","provider_id":"fresh","provider_name":"Fresh","base_url":"https://fresh.invalid/v1","env_key":"FRESH_KEY","wire_api":"responses"}]}`
	preview := call("provider_preview_import", `{"text":`+string(mustJSON(bundle))+`}`)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	var parsed struct {
		Added    []any  `json:"added"`
		Skipped  []any  `json:"skipped"`
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Added) != 1 || len(parsed.Skipped) != 0 || parsed.Revision == "" {
		t.Fatalf("preview: %+v", parsed)
	}
	bad := call("provider_import_bundle", `{"text":`+string(mustJSON(bundle))+`,"revision":"stale"}`)
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "已变化") {
		t.Fatalf("stale import: %d %s", bad.Code, bad.Body.String())
	}
	good := call("provider_import_bundle", `{"text":`+string(mustJSON(bundle))+`,"revision":"`+parsed.Revision+`"}`)
	if good.Code != http.StatusOK || strings.TrimSpace(good.Body.String()) != "1" {
		t.Fatalf("import: %d %s", good.Code, good.Body.String())
	}
	after, err := os.ReadFile(filepath.Join(dir, "profiles.json"))
	if err != nil || !strings.Contains(string(after), "fresh") {
		t.Fatalf("list after import: %q %v", after, err)
	}
}

func mustJSON(value string) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return encoded
}

func TestProviderExportCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := t.TempDir()
	exportDir := filepath.Join(dir, "downloads")
	if err := os.MkdirAll(exportDir, 0o700); err != nil {
		t.Fatal(err)
	}
	seed := `[{"id":"existing","name":"Existing","model":"m0","provider_id":"p0","provider_name":"P0","base_url":"http://127.0.0.1:1/v1","env_key":"K","wire_api":"responses"}]`
	if err := os.WriteFile(filepath.Join(dir, "profiles.json"), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	api.ProviderDir = dir
	api.ExportDir = exportDir
	call := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	exported := call("provider_export_file", "{}")
	if exported.Code != http.StatusOK {
		t.Fatalf("export: %d %s", exported.Code, exported.Body.String())
	}
	var plainPath string
	if err := json.Unmarshal(exported.Body.Bytes(), &plainPath); err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(plainPath) != exportDir {
		t.Fatalf("export path: %q", plainPath)
	}
	bundleBytes, err := os.ReadFile(plainPath)
	if err != nil || !strings.Contains(string(bundleBytes), "existing") {
		t.Fatalf("exported bundle: %q %v", bundleBytes, err)
	}
	encrypted := call("provider_export_encrypted_file", `{"passphrase":"correct horse"}`)
	if encrypted.Code != http.StatusOK {
		t.Fatalf("encrypted export: %d %s", encrypted.Code, encrypted.Body.String())
	}
	var encryptedPath string
	if err := json.Unmarshal(encrypted.Body.Bytes(), &encryptedPath); err != nil {
		t.Fatal(err)
	}
	container, err := os.ReadFile(encryptedPath)
	if err != nil || string(container[:4]) != "AIBK" {
		t.Fatalf("encrypted container: %q %v", container, err)
	}
	if strings.Contains(string(container), "existing") {
		t.Fatalf("plaintext leaked into encrypted export")
	}
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "go-core", "provider", "testdata", "container.hex"))
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	goldenBytes, err := hex.DecodeString(strings.TrimSpace(string(golden)))
	if err != nil {
		t.Fatal(err)
	}
	goldenJSON, _ := json.Marshal(goldenBytes)
	preview := call("provider_preview_encrypted_import", `{"content":`+string(goldenJSON)+`,"passphrase":"correct horse"}`)
	if preview.Code != http.StatusOK || !strings.Contains(preview.Body.String(), "schema_version") {
		t.Fatalf("encrypted preview: %d %s", preview.Code, preview.Body.String())
	}
	wrong := call("provider_preview_encrypted_import", `{"content":`+string(goldenJSON)+`,"passphrase":"wrong"}`)
	if wrong.Code != http.StatusBadRequest || !strings.Contains(wrong.Body.String(), "口令不对") {
		t.Fatalf("wrong passphrase: %d %s", wrong.Code, wrong.Body.String())
	}
}

func TestSkillsInspectCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	call := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\"skills_inspect\",\"args\":{}}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	unconfigured := call()
	if unconfigured.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured: %d %s", unconfigured.Code, unconfigured.Body.String())
	}
	root := filepath.Join(os.TempDir(), "agentisland-skills-bridge")
	_ = os.RemoveAll(root)
	defer os.RemoveAll(root)
	home := filepath.Join(root, "home")
	skillDir := filepath.Join(home, ".agents", "skills", "demo-skill")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("# demo"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixed := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(skillFile, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.toml")
	// The path is written as a TOML literal string (single quotes). A basic string
	// would treat the backslashes of a Windows path as escape starts: \U and \A
	// are invalid escapes, the parser reports a broken file, and the bridge
	// answers "Codex 配置不可读，原文件保留" instead of the snapshot under test.
	config := "model = " + "\"gpt-4o\"" + "\n\n[[skills.config]]\npath = " + "'" + skillFile + "'" + "\nenabled = false\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	api.CodexHome = root
	api.AgentHome = home
	snapshot := call()
	if snapshot.Code != http.StatusOK {
		t.Fatalf("inspect: %d %s", snapshot.Code, snapshot.Body.String())
	}
	var parsed struct {
		Revision string `json:"revision"`
		Entries  []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Linked  bool   `json:"linked"`
			Enabled bool   `json:"enabled"`
		} `json:"entries"`
		Writable bool   `json:"writable"`
		Notice   string `json:"notice"`
	}
	if err := json.Unmarshal(snapshot.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Revision) != 64 || len(parsed.Entries) != 1 || parsed.Entries[0].Name != "demo-skill" {
		t.Fatalf("snapshot: %+v", parsed)
	}
	if parsed.Entries[0].Enabled || !parsed.Writable || !strings.Contains(parsed.Notice, "不执行技能") {
		t.Fatalf("snapshot fields: %+v", parsed)
	}
}

func TestSkillsActivationCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	skillDir := filepath.Join(home, ".agents", "skills", "demo-skill")
	if err := os.MkdirAll(skillDir, 0o700); err != nil {
		t.Fatal(err)
	}
	skillFile := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillFile, []byte("# demo"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixed := time.Unix(1_700_000_000, 0)
	if err := os.Chtimes(skillFile, fixed, fixed); err != nil {
		t.Fatal(err)
	}
	api.CodexHome = filepath.Join(root, ".codex")
	api.ProviderDir = filepath.Join(root, "providers")
	if err := os.MkdirAll(api.CodexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(api.CodexHome, "config.toml")
	const original = "model = \"gpt-4o\"\n"
	if err := os.WriteFile(configPath, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	api.AgentHome = home
	invoke := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	inspected := invoke("skills_inspect", "{}")
	if inspected.Code != http.StatusOK {
		t.Fatalf("inspect: %d %s", inspected.Code, inspected.Body.String())
	}
	var snapshot map[string]any
	if err := json.Unmarshal(inspected.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	entries, _ := snapshot["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("expected one skill: %+v", snapshot)
	}
	first, _ := entries[0].(map[string]any)
	id, _ := first["id"].(string)
	revision, _ := snapshot["revision"].(string)
	args := "{\"operation\":{\"id\":\"" + id + "\",\"enabled\":false},\"revision\":\"" + revision + "\"}"
	preview := invoke("skills_preview", args)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(preview.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	planID, _ := parsed["plan_id"].(string)
	name, _ := parsed["name"].(string)
	if len(planID) != 64 || name != "demo-skill" {
		t.Fatalf("preview: %+v", parsed)
	}
	if parsed["before"] != true || parsed["after"] != false || parsed["linked"] != false {
		t.Fatalf("preview fields: %+v", parsed)
	}
	staleArgs := "{\"operation\":{\"id\":\"" + id + "\",\"enabled\":false},\"revision\":\"stale\"}"
	stale := invoke("skills_preview", staleArgs)
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "已变化") {
		t.Fatalf("stale preview: %d %s", stale.Code, stale.Body.String())
	}
	assertBytes := func(path, expected string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || string(data) != expected {
			t.Fatalf("%s: bytes=%q err=%v", filepath.Base(path), data, err)
		}
	}
	assertBytes(configPath, original)
	applyArgs := strings.TrimSuffix(args, "}") + ",\"planId\":\"" + planID + "\"}"
	rejected := invoke("skills_apply", strings.Replace(applyArgs, planID, "wrong", 1))
	if rejected.Code != http.StatusBadRequest || !strings.Contains(rejected.Body.String(), "预览不一致") {
		t.Fatalf("mismatched plan: %d %s", rejected.Code, rejected.Body.String())
	}
	applied := invoke("skills_apply", applyArgs)
	var result struct {
		Verified   bool
		BackupName string `json:"backup_name"`
	}
	if applied.Code != http.StatusOK || json.Unmarshal(applied.Body.Bytes(), &result) != nil || !result.Verified {
		t.Fatalf("apply: %d %s", applied.Code, applied.Body.String())
	}
	assertBytes(filepath.Join(api.ProviderDir, "backups", result.BackupName), original)
	assertBytes(configPath, original+"\n[[skills.config]]\npath = "+strconv.Quote(skillFile)+"\nenabled = false\n")
	assertBytes(skillFile, "# demo")
	if replay := invoke("skills_apply", applyArgs); replay.Code != http.StatusBadRequest || !strings.Contains(replay.Body.String(), "已变化") {
		t.Fatalf("stale apply: %d %s", replay.Code, replay.Body.String())
	}
}

func TestMcpInspectCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	call := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\"mcp_inspect\",\"args\":{}}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	unconfigured := call()
	if unconfigured.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured: %d %s", unconfigured.Code, unconfigured.Body.String())
	}
	root := filepath.Join(os.TempDir(), "agentisland-mcp-bridge")
	_ = os.RemoveAll(root)
	defer os.RemoveAll(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.toml")
	config := "[mcp_servers.alpha]\n" +
		"command = " + "\"alpha\"" + "\n" +
		"args = []\n" +
		"env_vars = []\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	api.CodexHome = root
	snapshot := call()
	if snapshot.Code != http.StatusOK {
		t.Fatalf("inspect: %d %s", snapshot.Code, snapshot.Body.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(snapshot.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	entries, _ := parsed["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("entries: %+v", parsed)
	}
	first, _ := entries[0].(map[string]any)
	draft, _ := first["draft"].(map[string]any)
	transport, _ := draft["transport"].(map[string]any)
	if transport["kind"] != "stdio" || transport["command"] != "alpha" {
		t.Fatalf("transport: %+v", transport)
	}
	if parsed["writable"] != true {
		t.Fatalf("writable: %+v", parsed)
	}
	notice, _ := parsed["notice"].(string)
	if !strings.Contains(notice, "未验证服务器连接") {
		t.Fatalf("notice: %q", notice)
	}
}

func TestMcpPreviewCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	root := filepath.Join(os.TempDir(), "agentisland-mcp-preview-bridge")
	_ = os.RemoveAll(root)
	defer os.RemoveAll(root)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.toml")
	config := "[mcp_servers.alpha]\n" +
		"command = " + "\"alpha\"" + "\n" +
		"args = []\n" +
		"env_vars = []\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	api.CodexHome = root
	invoke := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\""+command+"\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	inspected := invoke("mcp_inspect", "{}")
	if inspected.Code != http.StatusOK {
		t.Fatalf("inspect: %d %s", inspected.Code, inspected.Body.String())
	}
	var snapshot map[string]any
	if err := json.Unmarshal(inspected.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	revision, _ := snapshot["revision"].(string)
	if revision == "" {
		t.Fatalf("missing revision: %+v", snapshot)
	}
	args := "{\"operation\":{\"kind\":\"set_enabled\",\"name\":\"alpha\",\"enabled\":false},\"revision\":\"" + revision + "\"}"
	preview := invoke("mcp_preview", args)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview: %d %s", preview.Code, preview.Body.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(preview.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	planID, _ := parsed["plan_id"].(string)
	if len(planID) != 64 || parsed["action"] != "停用" || parsed["name"] != "alpha" {
		t.Fatalf("preview: %+v", parsed)
	}
	after, _ := parsed["after"].(map[string]any)
	if after == nil || after["enabled"] != false {
		t.Fatalf("after: %+v", parsed)
	}
	stale := invoke("mcp_preview", "{\"operation\":{\"kind\":\"remove\",\"name\":\"alpha\"},\"revision\":\"stale\"}")
	if stale.Code != http.StatusBadRequest || !strings.Contains(stale.Body.String(), "已变化") {
		t.Fatalf("stale preview: %d %s", stale.Code, stale.Body.String())
	}
}

func TestPromptBackupsCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	call := func(args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader("{\"cmd\":\"prompt_backups\",\"args\":"+args+"}"))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	unconfigured := call("{}")
	if unconfigured.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured: %d %s", unconfigured.Code, unconfigured.Body.String())
	}
	dir := filepath.Join(os.TempDir(), "agentisland-prompt-backups-bridge")
	_ = os.RemoveAll(dir)
	defer os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "instructions-11111111-1111-1111-1111-111111111111.md"
	if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stray.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	api.InstructionBackupsDir = dir
	listed := call("{}")
	if listed.Code != http.StatusOK {
		t.Fatalf("list: %d %s", listed.Code, listed.Body.String())
	}
	var parsed []map[string]any
	if err := json.Unmarshal(listed.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed) != 1 || parsed[0]["name"] != name {
		t.Fatalf("list: %+v", parsed)
	}
	unsupported := call("{\"target\":\"gemini\"}")
	if unsupported.Code != http.StatusBadRequest || !strings.Contains(unsupported.Body.String(), "不受支持") {
		t.Fatalf("unsupported target: %d %s", unsupported.Code, unsupported.Body.String())
	}
}

func TestTaskOpenSourceCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TasksPath = filepath.Join(t.TempDir(), "tasks.v1.json")
	document := `{
		"schema_version":1,"revision":7,
		"projects":[{"id":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","name":"产品","dependencies":[]}],
		"tasks":[{"id":"11111111-1111-4111-8111-111111111111","title":"整理发布清单","project_id":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","source":{"agent_id":"codex","session_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","thread_id":"019c6e27-e55b-73d1-87d8-4e01f1f75043"},"current_run_id":"22222222-2222-4222-8222-222222222222","created_ms":1700000000000,"updated_ms":1700000100000,"archived_ms":null,"revision":3}],
		"runs":[{"source":{"agent_id":"codex","session_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","thread_id":"019c6e27-e55b-73d1-87d8-4e01f1f75043"},"id":"22222222-2222-4222-8222-222222222222","task_id":"11111111-1111-4111-8111-111111111111","status":"ready","started_ms":1700000000000,"finished_ms":1700000100000,"revision":2}],
		"attentions":[],
		"artifacts":[],
		"evicted_artifacts":0,
		"event_receipts":[]
	}`
	if err := os.WriteFile(api.TasksPath, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	var launches []agents.Target
	api.LaunchSession = func(target agents.Target) error { launches = append(launches, target); return nil }
	invoke := func(command, args string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(`{"cmd":"`+command+`","args":`+args+`}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	for _, scenario := range []struct {
		name, args string
		wantURL    string
	}{{"task source", `{"id":"11111111-1111-4111-8111-111111111111","expectedRevision":7}`, "codex://threads/019c6e27-e55b-73d1-87d8-4e01f1f75043"},
		{"historical run", `{"id":"11111111-1111-4111-8111-111111111111","runId":"22222222-2222-4222-8222-222222222222","expectedRevision":7}`, "codex://threads/019c6e27-e55b-73d1-87d8-4e01f1f75043"}} {
		t.Run(scenario.name, func(t *testing.T) {
			before := len(launches)
			response := invoke("task_open_source", scenario.args)
			if response.Code != http.StatusOK || len(launches) != before+1 {
				t.Fatalf("%s: %d %s, launches %d", scenario.name, response.Code, response.Body.String(), len(launches))
			}
			target := launches[len(launches)-1]
			if target.URL == nil || *target.URL != scenario.wantURL || !target.ExactSession {
				t.Fatalf("%s target: %+v", scenario.name, target)
			}
		})
	}
	if response := invoke("task_open_source", `{"id":"11111111-1111-4111-8111-111111111111","expectedRevision":6}`); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"conflict"`) {
		t.Fatalf("stale revision: %d %s", response.Code, response.Body.String())
	}
	if len(launches) != 2 {
		t.Fatalf("refused request launched: %d", len(launches))
	}
}

func TestSessionCatalogCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	invoke := func(body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke",
			strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		Handler(api).ServeHTTP(response, request)
		return response
	}
	call := func() *httptest.ResponseRecorder { return invoke(`{"cmd":"session_catalog_read","args":{}}`) }
	unconfigured := call()
	if unconfigured.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured: %d %s", unconfigured.Code, unconfigured.Body.String())
	}
	root := t.TempDir()
	sessions := filepath.Join(root, "codex", "sessions", "2026", "01", "01")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	id := "11111111-1111-1111-1111-111111111111"
	file := filepath.Join(sessions, "rollout-"+id+".jsonl")
	header := "{\"type\":\"session_meta\",\"payload\":{\"id\":\"" + id + "\"}}"
	if err := os.WriteFile(file, []byte(header+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	api.CodexHome = filepath.Join(root, "codex")
	api.AgentHome = home
	listed := call()
	if listed.Code != http.StatusOK {
		t.Fatalf("catalog: %d %s", listed.Code, listed.Body.String())
	}
	var parsed map[string]any
	if err := json.Unmarshal(listed.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	generation, _ := parsed["generation"].(string)
	if len(generation) != 36 {
		t.Fatalf("generation: %+v", parsed)
	}
	items, _ := parsed["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items: %+v", parsed)
	}
	first, _ := items[0].(map[string]any)
	if first["identifier"] != id || first["name"] != "Codex" {
		t.Fatalf("item: %+v", first)
	}
	target, _ := first["target"].(map[string]any)
	if target["exactSession"] != true || target["url"] != "codex://threads/"+id {
		t.Fatalf("target: %+v", target)
	}
	openBody, err := json.Marshal(map[string]any{
		"cmd": "session_catalog_open", "args": map[string]any{"generation": generation, "source": first["source"]},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := invoke(string(openBody)); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured launcher: %d %s", got.Code, got.Body.String())
	}
	var launches int
	api.LaunchSession = func(target agents.Target) error {
		launches++
		if target.BundleID == nil || *target.BundleID != "com.openai.codex" || target.URL == nil || *target.URL != "codex://threads/"+id {
			t.Fatalf("unexpected launcher target: %+v", target)
		}
		return nil
	}
	if got := invoke(string(openBody)); got.Code != http.StatusOK || launches != 1 {
		t.Fatalf("open: %d %s, launches %d", got.Code, got.Body.String(), launches)
	}
	if got := call(); got.Code != http.StatusOK {
		t.Fatalf("refresh: %d %s", got.Code, got.Body.String())
	}
	if got := invoke(string(openBody)); got.Code != http.StatusBadRequest || launches != 1 || !strings.Contains(got.Body.String(), "目录已更新") {
		t.Fatalf("stale open: %d %s, launches %d", got.Code, got.Body.String(), launches)
	}
}

func TestChiefResourcesSnapshotCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	invoke := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(`{"cmd":"chief_resources_snapshot","args":{}}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		api.Routes().ServeHTTP(response, request)
		return response
	}
	if got := invoke(); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured status: %d", got.Code)
	}
	api.ChiefResourcesPath = filepath.Join(t.TempDir(), "chief-resources.v1.json")
	if got := invoke(); got.Code != http.StatusOK || strings.TrimSpace(got.Body.String()) != `{"schema_version":1,"revision":0,"profiles":[]}` {
		t.Fatalf("missing store response: %d %s", got.Code, got.Body.String())
	}
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "go-core", "chiefresource", "testdata", "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Snapshot json.RawMessage `json:"snapshot"`
	}
	if err := json.Unmarshal(golden, &fixture); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(api.ChiefResourcesPath, fixture.Snapshot, 0o600); err != nil {
		t.Fatal(err)
	}
	got := invoke()
	if !json.Valid(got.Body.Bytes()) || got.Code != http.StatusOK {
		t.Fatalf("stored snapshot response: %d %s", got.Code, got.Body.String())
	}
	var snapshot struct {
		Revision uint64
		Profiles []struct{ Name string }
	}
	if err := json.Unmarshal(got.Body.Bytes(), &snapshot); err != nil || snapshot.Revision != 3 || len(snapshot.Profiles) != 1 || snapshot.Profiles[0].Name != "planner" {
		t.Fatalf("stored snapshot differs: %+v, %v", snapshot, err)
	}
	if err := os.WriteFile(api.ChiefResourcesPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := invoke(); got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), `"code":"read_only"`) {
		t.Fatalf("corrupt store response: %d %s", got.Code, got.Body.String())
	}
}

func TestWorkbenchBrowserPersistsChiefResources(t *testing.T) {
	browserCheck := os.Getenv("AGENTISLAND_GO_BROWSER_CHECK")
	if browserCheck == "" {
		t.Skip("run scripts/test-go-desktop.py to include the browser regression")
	}
	api := fixtureAPI(t, 0)
	api.BootRoute = "tasks"
	api.TasksPath = filepath.Join(t.TempDir(), "tasks.v1.json")
	api.ChiefResourcesPath = filepath.Join(t.TempDir(), "chief-resources.v1.json")
	server := httptest.NewServer(Handler(api))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", browserCheck, "test-go-desktop-chief-resources.mjs")
	cmd.Env = append(os.Environ(),
		"AGENTISLAND_GO_DESKTOP_URL="+server.URL,
		"AGENTISLAND_GO_DESKTOP_CHIEF_RESOURCES="+api.ChiefResourcesPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		browserBlocked(t, err, out)
	}
	t.Logf("%s", out)
}

func TestWorkbenchBrowserOpensSessionCatalog(t *testing.T) {
	browserCheck := os.Getenv("AGENTISLAND_GO_BROWSER_CHECK")
	if browserCheck == "" {
		t.Skip("run scripts/test-go-desktop.py to include the browser regression")
	}
	api := fixtureAPI(t, 0)
	api.BootRoute = "sessions"
	api.AgentHome = t.TempDir()
	api.CodexHome = t.TempDir()
	api.TasksPath = filepath.Join(t.TempDir(), "tasks.v1.json")
	root := filepath.Join(api.CodexHome, "sessions")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	const id = "11111111-1111-1111-1111-111111111111"
	path := filepath.Join(root, "rollout-"+id+".jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session_meta","payload":{"id":"`+id+`"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	launches := make(chan agents.Target, 1)
	api.LaunchSession = func(target agents.Target) error { launches <- target; return nil }
	server := httptest.NewServer(Handler(api))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", browserCheck, "test-go-desktop-sessions.mjs")
	cmd.Env = append(os.Environ(), "AGENTISLAND_GO_DESKTOP_URL="+server.URL,
		// The regression deletes this file mid-session to make the catalog refuse;
		// a stale-source message is only testable on a source that really went away.
		"AGENTISLAND_GO_DESKTOP_SESSION_FILE="+path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		browserBlocked(t, err, out)
	}
	t.Logf("%s", out)
	select {
	case target := <-launches:
		if target.URL == nil || *target.URL != "codex://threads/"+id {
			t.Fatalf("launched target: %+v", target)
		}
	default:
		t.Fatal("launcher was not called")
	}
}

const SNAPSHOT_BODY = `{"cmd":"schedule_snapshot","args":{}}`
const UNKNOWN_BODY = `{"cmd":"no_such_command"}`

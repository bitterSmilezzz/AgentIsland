package uiassets

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const navigationTaskID = "11111111-1111-4111-8111-111111111111"
const navigationRunID = "22222222-2222-4222-8222-222222222222"

func navigationFixture(t *testing.T) *API {
	t.Helper()
	api := fixtureAPI(t, 0)
	api.Window = &fakeWindow{visible: true}
	api.Workbench = &fakeWindow{}
	api.TasksPath = filepath.Join(t.TempDir(), "tasks.v1.json")
	golden, err := os.ReadFile(filepath.Join("..", "..", "..", "go-core", "tasks", "testdata", "tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(api.TasksPath, bytes.Replace(golden, []byte(`"state": "resolved"`), []byte(`"state": "open"`), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	return api
}

func navigationCall(t *testing.T, api *API, shell, command, args string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"cmd":%q,"args":%s}`, command, args)
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(shellHeader, shell)
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	return response
}

func navigationDrain(t *testing.T, api *API, shell string) []string {
	t.Helper()
	response := navigationCall(t, api, shell, "drain_navigation", "{}")
	var actions []string
	if err := json.Unmarshal(response.Body.Bytes(), &actions); err != nil || actions == nil || response.Code != http.StatusOK {
		t.Fatalf("navigation drain: status %d, body %s, error %v", response.Code, response.Body.String(), err)
	}
	return actions
}

func TestTaskWorkbenchValidatesAndQueuesOnlyForWorkbench(t *testing.T) {
	api := navigationFixture(t)
	workbench := api.Workbench.(*fakeWindow)
	resident := api.Window.(*fakeWindow)
	for _, test := range []struct{ args, message string }{
		{fmt.Sprintf(`{"id":%q,"runId":%q,"expectedRevision":6}`, navigationTaskID, navigationRunID), "任务已更新，请重新点击"},
		{fmt.Sprintf(`{"id":%q,"runId":null,"expectedRevision":7}`, navigationTaskID), "这次运行已更新，请重新点击"},
		{`{"id":"unknown","expectedRevision":7}`, "任务已归档或不可用"},
	} {
		response := navigationCall(t, api, "island", "task_show_workbench", test.args)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), test.message) {
			t.Fatalf("invalid request: %d %s", response.Code, response.Body.String())
		}
	}
	if workbench.shows != 0 || len(navigationDrain(t, api, "workbench")) != 0 {
		t.Fatal("rejected selections affected the workbench")
	}
	for _, args := range []string{`{"id":null}`, fmt.Sprintf(`{"id":%q,"runId":%q,"expectedRevision":7}`, navigationTaskID, navigationRunID)} {
		if response := navigationCall(t, api, "island", "task_show_workbench", args); response.Code != http.StatusOK {
			t.Fatalf("task navigation: %d %s", response.Code, response.Body.String())
		}
	}
	if workbench.shows != 2 || resident.shows != 0 || !resident.visible {
		t.Fatalf("wrong window activated: workbench %+v, island %+v", workbench, resident)
	}
	for _, shell := range []string{"", "island", "sidebar", "unknown"} {
		if actions := navigationDrain(t, api, shell); len(actions) != 0 {
			t.Fatalf("%q drained workbench navigation: %v", shell, actions)
		}
	}
	want := []string{"Tasks", fmt.Sprintf("Task(%q)", navigationTaskID)}
	if actions := navigationDrain(t, api, "workbench"); !slices.Equal(actions, want) {
		t.Fatalf("workbench actions: got %v, want %v", actions, want)
	}
	if actions := navigationDrain(t, api, "workbench"); len(actions) != 0 {
		t.Fatalf("navigation replayed twice: %v", actions)
	}
}

func TestNavigationSignalSurvivesAFullEventQueueAndReconnect(t *testing.T) {
	var hub eventHub
	resident := hub.subscribe("sidebar")
	first := hub.subscribe("workbench")
	for range cap(first.events) {
		hub.broadcast("settings://changed", nil)
	}
	for i := range 35 {
		hub.enqueueNavigation(fmt.Sprint(i))
	}
	select {
	case <-first.navigation:
	default:
		t.Fatal("full update channel blocked the navigation signal")
	}
	select {
	case <-resident.navigation:
		t.Fatal("resident window was signalled")
	default:
	}
	hub.unsubscribe(first)
	reconnected := hub.subscribe("workbench")
	select {
	case <-reconnected.navigation:
	default:
		t.Fatal("reconnected workbench was not notified of its queue")
	}
	pending := hub.drainNavigation("workbench")
	if len(pending) != 32 || pending[0] != "3" || pending[31] != "34" {
		t.Fatalf("unexpected replay: %v", pending)
	}
}

func TestWorkbenchBrowserOpensAttentionTask(t *testing.T) {
	browserCheck := os.Getenv("AGENTISLAND_GO_BROWSER_CHECK")
	if browserCheck == "" {
		t.Skip("run scripts/test-go-desktop.py to include the browser regression")
	}
	api := navigationFixture(t)
	server := httptest.NewServer(Handler(api))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", browserCheck, "test-go-desktop-task-navigation.mjs")
	cmd.Env = append(os.Environ(), "AGENTISLAND_GO_DESKTOP_URL="+server.URL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("task navigation browser check: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

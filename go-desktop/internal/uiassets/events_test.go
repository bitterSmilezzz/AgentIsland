package uiassets

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func openEventStream(t *testing.T, api *API) (*bufio.Scanner, func()) {
	t.Helper()
	server := httptest.NewServer(Handler(api))
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get(server.URL + "/api/events")
	if err != nil {
		server.Close()
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		server.Close()
		t.Fatalf("events status: %d", response.StatusCode)
	}
	scanner := bufio.NewScanner(response.Body)
	return scanner, func() {
		response.Body.Close()
		server.Close()
	}
}
func nextEvent(t *testing.T, scanner *bufio.Scanner) map[string]any {
	t.Helper()
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var envelope map[string]any
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &envelope); err != nil {
			t.Fatalf("event frame is not json: %v", err)
		}
		return envelope
	}
	t.Fatalf("event stream ended before the expected event: %v", scanner.Err())
	return nil
}
func postCommand(t *testing.T, api *API, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	return response
}
func TestEventStreamPublishesTaskAndSettingChanges(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TasksPath = t.TempDir() + "/tasks.v1.json"
	scanner, closeStream := openEventStream(t, api)
	defer closeStream()
	create := postCommand(t, api, `{"cmd":"task_create","args":{"title":"Event fixture","expectedRevision":0}}`)
	if create.Code != http.StatusOK {
		t.Fatalf("create: %d %s", create.Code, create.Body.String())
	}
	event := nextEvent(t, scanner)
	if event["event"] != "tasks://changed" {
		t.Fatalf("task event: %v", event)
	}
	if _, ok := event["payload"].(float64); !ok {
		t.Fatalf("task event must carry the revision: %v", event)
	}
	patch := postCommand(t, api, `{"cmd":"patch_settings","args":{"patch":{}}}`)
	if patch.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", patch.Code, patch.Body.String())
	}
	event = nextEvent(t, scanner)
	if event["event"] != "settings://changed" {
		t.Fatalf("settings event: %v", event)
	}
	payload, ok := event["payload"].(map[string]any)
	if !ok || payload["appearance"] == nil {
		t.Fatalf("settings event must carry the saved document: %v", event)
	}
}
func TestEventStreamRefusesForeignRequestsAndSkipsRejectedWrites(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TasksPath = t.TempDir() + "/tasks.v1.json"
	scanner, closeStream := openEventStream(t, api)
	defer closeStream()
	stale := postCommand(t, api, `{"cmd":"task_archive","args":{"id":"missing","expectedRevision":99,"archived":true}}`)
	if stale.Code != http.StatusBadRequest {
		t.Fatalf("stale archive: %d %s", stale.Code, stale.Body.String())
	}
	created := postCommand(t, api, `{"cmd":"task_create","args":{"title":"Event fixture","expectedRevision":0}}`)
	if created.Code != http.StatusOK {
		t.Fatalf("create after stale write: %d %s", created.Code, created.Body.String())
	}
	if event := nextEvent(t, scanner); event["event"] != "tasks://changed" || event["payload"] != float64(1) {
		t.Fatalf("only the committed task change should publish: %v", event)
	}
	get := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	blocked := httptest.NewRecorder()
	get.Header.Set("Sec-Fetch-Site", "cross-site")
	Handler(api).ServeHTTP(blocked, get)
	if blocked.Code != http.StatusForbidden {
		t.Fatalf("cross-site stream: %d", blocked.Code)
	}
	method := httptest.NewRequest(http.MethodPost, "/api/events", nil)
	refused := httptest.NewRecorder()
	Handler(api).ServeHTTP(refused, method)
	if refused.Code != http.StatusMethodNotAllowed {
		t.Fatalf("post stream: %d", refused.Code)
	}
}

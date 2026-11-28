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

	"agentisland.local/core/tasks"
)

func writeTaskStore(t *testing.T, api *API, data tasks.Data) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(api.TasksPath), 0o700); err != nil {
		t.Fatal(err)
	}
	buffer, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(api.TasksPath, buffer, 0o600); err != nil {
		t.Fatal(err)
	}
}

func baseDocument(t *testing.T, api *API) tasks.Data {
	t.Helper()
	data := tasks.Default()
	data.Revision = 7
	data.Projects = append(data.Projects, tasks.Project{ID: "6ba7b810-9dad-11d1-80b4-00c04fd430c8", Name: "产品"})
	writeTaskStore(t, api, data)
	return data
}

func TestTaskEditCommandsRevalidateAndRepublish(t *testing.T) {
	for _, scenario := range []struct {
		name, command, args string
		wantTitle           string
		wantCode            string
	}{{
		name: "create task", command: "task_create",
		args:      `{"title":"整理发布清单","projectId":"6ba7b810-9dad-11d1-80b4-00c04fd430c8","expectedRevision":7}`,
		wantTitle: "整理发布清单",
	}, {
		name: "stale revision refused", command: "task_create",
		args:     `{"title":"过期版本","expectedRevision":6}`,
		wantCode: "stale_revision",
	}, {
		name: "unknown project refused", command: "task_create",
		args:     `{"title":"未知项目","projectId":"9f2c4a1e-1111-4a2b-9c3d-5e6f7a8b9c0d","expectedRevision":7}`,
		wantCode: "not_found",
	}, {
		name: "credential title refused", command: "task_create",
		args:     `{"title":"` + "sk-" + `testcredentialvalue12345","expectedRevision":7}`,
		wantCode: "invalid_input",
	}} {
		t.Run(scenario.name, func(t *testing.T) {
			api := fixtureAPI(t, 0)
			api.TasksPath = filepath.Join(t.TempDir(), "tasks.v1.json")
			baseDocument(t, api)
			request := httptest.NewRequest(http.MethodPost, "/api/invoke",
				strings.NewReader(`{"cmd":"`+scenario.command+`","args":`+scenario.args+`}`))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			Handler(api).ServeHTTP(response, request)
			if scenario.wantCode != "" {
				if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"`+scenario.wantCode+`"`) {
					t.Fatalf("%s: %d %s", scenario.name, response.Code, response.Body.String())
				}
				data, err := (tasks.Store{Path: api.TasksPath}).Load()
				if err != nil || data.Revision != 7 {
					t.Fatalf("refused edit changed the store: %v %+v", err, data)
				}
				return
			}
			if response.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", scenario.name, response.Code, response.Body.String())
			}
			var next tasks.Data
			if err := json.Unmarshal(response.Body.Bytes(), &next); err != nil {
				t.Fatal(err)
			}
			if next.Revision != 8 || len(next.Tasks) != 1 || next.Tasks[0].Title != scenario.wantTitle {
				t.Fatalf("next document: %+v", next)
			}
			loaded, err := (tasks.Store{Path: api.TasksPath}).Load()
			if err != nil || loaded.Revision != 8 {
				t.Fatalf("republished store: %v %+v", err, loaded)
			}
		})
	}
}

func TestTaskBoardAndProgressMutations(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TasksPath = filepath.Join(t.TempDir(), "tasks.v1.json")
	baseDocument(t, api)
	// Seed a task in the queued column.
	created := invokeTask(t, api, `{"cmd":"task_create","args":{"title":"跟进评审","expectedRevision":7}}`)
	var board tasks.Data
	if err := json.Unmarshal(created.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	taskID := board.Tasks[0].ID
	// Dragging from queued to finished without a concrete status is refused.
	response := invokeTask(t, api, fmt.Sprintf(`{"cmd":"task_board_change_status","args":{"id":%q,"sourceColumn":"queued","targetColumn":"finished","status":"running","expectedRevision":%d}}`, taskID, board.Revision))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "所选本地进度与拖放目标不匹配") {
		t.Fatalf("mismatched status: %d %s", response.Code, response.Body.String())
	}
	// A valid queued → running drag records local progress.
	response = invokeTask(t, api, fmt.Sprintf(`{"cmd":"task_board_change_status","args":{"id":%q,"sourceColumn":"queued","targetColumn":"running","status":"running","expectedRevision":%d}}`, taskID, board.Revision))
	if response.Code != http.StatusOK {
		t.Fatalf("status drag: %d %s", response.Code, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	if board.Tasks[0].CurrentRunID == nil || board.Runs[len(board.Runs)-1].Status != "running" {
		t.Fatalf("board drag did not record progress: %+v", board)
	}
	// Moving to the same project group is a noop that does not bump the revision.
	response = invokeTask(t, api, fmt.Sprintf(`{"cmd":"task_board_move_project","args":{"id":%q,"sourceColumn":"running","projectId":null,"expectedRevision":%d}}`, taskID, board.Revision))
	if response.Code != http.StatusOK {
		t.Fatalf("project drag: %d %s", response.Code, response.Body.String())
	}
	var unchanged tasks.Data
	if err := json.Unmarshal(response.Body.Bytes(), &unchanged); err != nil {
		t.Fatal(err)
	}
	if unchanged.Revision != board.Revision {
		t.Fatalf("noop drag bumped revision: %+v", unchanged)
	}
}

func invokeTask(t *testing.T, api *API, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	return response
}

func TestTaskProgressRecordsArtifactContent(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TasksPath = filepath.Join(t.TempDir(), "tasks.v1.json")
	baseDocument(t, api)
	response := invokeTask(t, api, `{"cmd":"task_record_progress","args":{"id":"missing","status":"ready","artifactTitle":"发布清单","artifactContent":"## 步骤\n- 完成","expectedRevision":7}}`)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "任务不存在") {
		t.Fatalf("missing task: %d %s", response.Code, response.Body.String())
	}
	created := invokeTask(t, api, `{"cmd":"task_create","args":{"title":"发布收尾","expectedRevision":7}}`)
	var board tasks.Data
	if err := json.Unmarshal(created.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	taskID := board.Tasks[0].ID
	progress := invokeTask(t, api, fmt.Sprintf(`{"cmd":"task_record_progress","args":{"id":%q,"status":"ready","artifactTitle":"发布清单","artifactContent":"## 步骤\n- 完成","expectedRevision":%d}}`, taskID, board.Revision))
	if progress.Code != http.StatusOK {
		t.Fatalf("progress: %d %s", progress.Code, progress.Body.String())
	}
	if err := json.Unmarshal(progress.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	artifact := board.Artifacts[len(board.Artifacts)-1]
	if artifact.LocalContent == nil || artifact.LocalContent.Bytes == 0 {
		t.Fatalf("artifact body missing: %+v", artifact)
	}
	root := filepath.Join(filepath.Dir(api.TasksPath), "task-artifact-content")
	_, err := (tasks.BlobStore{Root: root}).Read(artifact.LocalContent.SHA256, artifact.LocalContent.Bytes)
	if err != nil {
		t.Fatalf("blob read: %v", err)
	}
}

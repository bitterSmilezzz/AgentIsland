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

	"agentisland.local/core/plan"
)

func claudePlanCall(t *testing.T, api *API, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	return response
}

func newClaudePlanAPI(t *testing.T) (*API, string) {
	t.Helper()
	base := t.TempDir()
	claude := filepath.Join(base, ".claude")
	if err := os.MkdirAll(claude, 0o700); err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"model":"claude-sonnet-4"}`)
	body = append(body, byte(10))
	// Through the product's own write path: on an elevated Windows token a plain
	// os.WriteFile is owned by BUILTIN\\Administrators, which the privacy predicate
	// refuses, and the fixture would fail for a reason unrelated to this test.
	if err := plan.WriteOwnedFile(filepath.Join(claude, "settings.json"), body); err != nil {
		t.Fatal(err)
	}
	records := filepath.Join(base, "settings")
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	return &API{ClaudeHome: claude, SettingsDir: records}, claude
}

func TestClaudePlanStatusAndConfigPreview(t *testing.T) {
	api, _ := newClaudePlanAPI(t)
	status := claudePlanCall(t, api, `{"cmd":"claude_plan_status","args":{}}`)
	if status.Code != http.StatusOK {
		t.Fatalf("status code %d: %s", status.Code, status.Body.String())
	}
	var current plan.Status
	if err := json.Unmarshal(status.Body.Bytes(), &current); err != nil {
		t.Fatal(err)
	}
	if current.State != "paused" || current.Configuration == nil || current.Configuration.Revision == "" {
		t.Fatalf("status: %+v", current)
	}
	revision := current.Configuration.Revision
	preview := claudePlanCall(t, api, fmt.Sprintf(`{"cmd":"claude_plan_preview","args":{"action":"enable","revision":"%s"}}`, revision))
	if preview.Code != http.StatusOK {
		t.Fatalf("preview code %d: %s", preview.Code, preview.Body.String())
	}
	var pending plan.Preview
	if err := json.Unmarshal(preview.Body.Bytes(), &pending); err != nil || pending.PlanID == "" {
		t.Fatalf("preview: %+v %v", pending, err)
	}
	applied := claudePlanCall(t, api, fmt.Sprintf(`{"cmd":"claude_plan_apply","args":{"planId":"%s"}}`, pending.PlanID))
	if applied.Code != http.StatusOK {
		t.Fatalf("apply code %d: %s", applied.Code, applied.Body.String())
	}
	var result plan.Applied
	if err := json.Unmarshal(applied.Body.Bytes(), &result); err != nil || !result.Verified || !result.Installed {
		t.Fatalf("applied: %+v %v", result, err)
	}
	after := claudePlanCall(t, api, `{"cmd":"claude_plan_status","args":{}}`)
	var next plan.Status
	if err := json.Unmarshal(after.Body.Bytes(), &next); err != nil || next.Configuration == nil || !next.Configuration.Installed {
		t.Fatalf("after: %+v %v", next, err)
	}
	cancel := claudePlanCall(t, api, `{"cmd":"claude_plan_cancel","args":{}}`)
	if cancel.Code != http.StatusOK {
		t.Fatalf("cancel code %d", cancel.Code)
	}
}

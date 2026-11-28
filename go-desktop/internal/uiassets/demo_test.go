package uiassets

import (
	"net/http"
	"strings"
	"testing"
)

func TestDemoEngineStateAndReport(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.Demo = true
	state := layoutCall(api, "get_engine_state", "{}")
	if state.Code != http.StatusOK || !strings.Contains(state.Body.String(), "\"demo\":true") || !strings.Contains(state.Body.String(), "\"snapshots\"") || !strings.Contains(state.Body.String(), "\"id\":\"claude\"") {
		t.Fatalf("state: %d %s", state.Code, state.Body.String())
	}
	report := layoutCall(api, "get_report", `{"agentId":""}`)
	if report.Code != http.StatusOK || !strings.Contains(report.Body.String(), "\"tokens24h\":12080000") || !strings.Contains(report.Body.String(), "\"hourly30d\"") {
		t.Fatalf("report: %d %s", report.Code, report.Body.String())
	}
	api.Demo = false
	if got := layoutCall(api, "get_engine_state", "{}"); got.Code != http.StatusServiceUnavailable || !strings.Contains(got.Body.String(), "引擎采样尚未接入") {
		t.Fatalf("without engine: %d %s", got.Code, got.Body.String())
	}
	if got := layoutCall(api, "get_report", `{"agentId":""}`); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("without report: %d %s", got.Code, got.Body.String())
	}
	api.EngineState = func() any { return map[string]any{"snapshots": []any{}} }
	if got := layoutCall(api, "get_engine_state", "{}"); got.Code != http.StatusOK || !strings.Contains(got.Body.String(), "\"snapshots\"") {
		t.Fatalf("engine state: %d %s", got.Code, got.Body.String())
	}
	if got := layoutCall(api, "get_report", `{"agentId":""}`); got.Code != http.StatusOK || strings.TrimSpace(got.Body.String()) != "null" {
		t.Fatalf("engine report without tokens: %d %s", got.Code, got.Body.String())
	}
}

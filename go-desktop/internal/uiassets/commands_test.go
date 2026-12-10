package uiassets

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/audit"
	"agentisland.local/core/events"
	"agentisland.local/core/forecast"
	"agentisland.local/core/otlp"
	"agentisland.local/core/placement"
	"agentisland.local/core/report"
	"agentisland.local/core/settings"
	"agentisland.local/core/trees"
	"time"
)

func TestProviderScanAndSaveSettingsCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model_provider = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	api.CodexHome = home
	scanned := layoutCall(api, "provider_scan_tools", "{}")
	if scanned.Code != http.StatusOK || !strings.Contains(scanned.Body.String(), "\"installed\":true") {
		t.Fatalf("scan: %d %s", scanned.Code, scanned.Body.String())
	}
	api.SettingsDir = t.TempDir()
	saved := layoutCall(api, "save_settings", `{"dock_edge":"left"}`)
	if saved.Code != http.StatusOK || !strings.Contains(saved.Body.String(), "\"dock_edge\":\"left\"") {
		t.Fatalf("save: %d %s", saved.Code, saved.Body.String())
	}
	if got := settings.NewStore(api.SettingsDir).Load().DockEdge; got != "left" {
		t.Fatalf("persisted: %s", got)
	}
}

func TestTokenForecastCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	absent := layoutCall(api, "token_forecast", "{}")
	if absent.Code != http.StatusServiceUnavailable {
		t.Fatalf("absent: %d %s", absent.Code, absent.Body.String())
	}
	api.TokenForecast = func() *forecast.Report { return nil }
	if unknown := layoutCall(api, "token_forecast", "{}"); unknown.Code != http.StatusOK || strings.TrimSpace(unknown.Body.String()) != "null" {
		t.Fatalf("unknown forecast: %d %s", unknown.Code, unknown.Body.String())
	}
	api.TokenForecast = func() *forecast.Report {
		result := forecast.Evaluate(12080000, 0.84, 0, time.UnixMilli(1781488800000))
		return &result
	}
	report := layoutCall(api, "token_forecast", "{}")
	if report.Code != http.StatusOK || !strings.Contains(report.Body.String(), "\"projectedMonthEndTokens\"") || !strings.Contains(report.Body.String(), "\"forecastSummary\"") {
		t.Fatalf("report: %d %s", report.Code, report.Body.String())
	}
}

func TestAgentProcessTreeCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	if got := layoutCall(api, "agent_process_tree", `{"agent":"codex"}`); got.Code != http.StatusOK || strings.TrimSpace(got.Body.String()) != "null" {
		t.Fatalf("without sampler: %d %s", got.Code, got.Body.String())
	}
	api.AgentTree = func(agent string) (trees.Report, bool) {
		if agent != "codex" {
			return trees.Report{}, false
		}
		return trees.Report{RootPID: 7, SubprocessCount: 2, TotalMemoryText: "—", TotalCPUText: "1.0%"}, true
	}
	report := layoutCall(api, "agent_process_tree", `{"agent":"codex"}`)
	if report.Code != http.StatusOK || !strings.Contains(report.Body.String(), "\"rootPid\":7") {
		t.Fatalf("tree: %d %s", report.Code, report.Body.String())
	}
	missing := layoutCall(api, "agent_process_tree", `{"agent":"other"}`)
	if missing.Code != http.StatusOK || strings.TrimSpace(missing.Body.String()) != "null" {
		t.Fatalf("missing: %d %s", missing.Code, missing.Body.String())
	}
}

type recordingFrames struct {
	last placement.Frame
}

func (r *recordingFrames) Bounds() (placement.Frame, bool)      { return r.last, true }
func (r *recordingFrames) SetFrame(frame placement.Frame) error { r.last = frame; return nil }
func (r *recordingFrames) WorkArea(mode string, x, y float64) (placement.Area, bool) {
	return placement.Area{X: 0, Y: 0, W: 1440, H: 900}, true
}

func TestWindowControlCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.SettingsDir = t.TempDir()
	frames := &recordingFrames{}
	api.Frames = frames
	reposition := layoutCall(api, "reposition_now", `{"width":240,"height":64}`)
	if reposition.Code != http.StatusOK || frames.last.W != 240 || frames.last.H != 64 {
		t.Fatalf("reposition: %d %+v", reposition.Code, frames.last)
	}
	collapse := layoutCall(api, "collapse_to_tray", "{}")
	if collapse.Code != http.StatusOK {
		t.Fatalf("collapse: %d %s", collapse.Code, collapse.Body.String())
	}
}

func TestNotifyAndClearEventCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	unknown := layoutCall(api, "notify_external", `{"agent":"nobody","kind":"attention","message":"x","detail":""}`)
	if unknown.Code != http.StatusOK || strings.TrimSpace(unknown.Body.String()) != "false" {
		t.Fatalf("unknown: %d %s", unknown.Code, unknown.Body.String())
	}
	queue := events.NewQueue()
	api.TaskEvents = queue
	accepted := layoutCall(api, "notify_external", `{"agent":"codex","kind":"confirm","message":"需要确认","detail":"详情"}`)
	if accepted.Code != http.StatusOK || strings.TrimSpace(accepted.Body.String()) != "true" || queue.Head() == nil || queue.Head().EventType != "attention" || queue.Head().Message == nil || *queue.Head().Message != "需要确认" {
		t.Fatalf("accepted: %d %s %+v", accepted.Code, accepted.Body.String(), queue.Head())
	}
	id := queue.Head().ID
	cleared := layoutCall(api, "clear_latest_event", "{}")
	if cleared.Code != http.StatusOK || queue.Head() != nil {
		t.Fatalf("cleared: %d %s %+v", cleared.Code, cleared.Body.String(), queue.Head())
	}
	if _, ok := queue.Find(id); ok {
		t.Fatal("cleared event still found")
	}
}

func TestAuditReportCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.AuditCSV = func() audit.Export {
		return audit.Export{Filename: "AgentIsland_Audit_test.csv", Content: "Timestamp,AgentID\n1,codex\n"}
	}
	export := layoutCall(api, "audit_report_csv", "{}")
	if export.Code != http.StatusOK || !strings.Contains(export.Body.String(), "AgentIsland_Audit_test.csv") {
		t.Fatalf("export: %d %s", export.Code, export.Body.String())
	}
	text := layoutCall(api, "report_text", `{"format":"csv"}`)
	if text.Code != http.StatusOK || !strings.Contains(text.Body.String(), "Timestamp,AgentID") {
		t.Fatalf("text: %d %s", text.Code, text.Body.String())
	}
	api.AuditMarkdown = func() audit.Export {
		return audit.Export{Filename: "AgentIsland_Audit_test.md", Content: "# report\n"}
	}
	markdownExport := layoutCall(api, "audit_report_markdown", "{}")
	if markdownExport.Code != http.StatusOK || !strings.Contains(markdownExport.Body.String(), "AgentIsland_Audit_test.md") {
		t.Fatalf("markdown export: %d %s", markdownExport.Code, markdownExport.Body.String())
	}
	markdown := layoutCall(api, "report_text", `{"format":"md"}`)
	if markdown.Code != http.StatusOK || strings.TrimSpace(markdown.Body.String()) != "\"# report\\n\"" {
		t.Fatalf("markdown: %d %s", markdown.Code, markdown.Body.String())
	}
}

func TestTerminateAgentCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	var gotAgent string
	var gotPID *int
	api.TerminateAgent = func(agent string, pid *int) TerminateReceipt {
		gotAgent = agent
		gotPID = pid
		if pid == nil {
			return TerminateReceipt{Reason: "没有进程号"}
		}
		return TerminateReceipt{Terminated: true, Reason: "已终止"}
	}
	response := layoutCall(api, "terminate_agent", `{"pid":4242,"agent_id":"codex"}`)
	if response.Code != http.StatusOK || gotAgent != "codex" || gotPID == nil || *gotPID != 4242 {
		t.Fatalf("terminate: %d %s %q %v", response.Code, response.Body.String(), gotAgent, gotPID)
	}
	// The receipt has to reach the caller: a bare nil answer is what made the
	// interface unable to say whether anything happened.
	if !strings.Contains(response.Body.String(), `"terminated":true`) {
		t.Fatalf("the receipt must reach the caller: %s", response.Body.String())
	}
	missing := layoutCall(api, "terminate_agent", `{"agent_id":"codex"}`)
	if missing.Code != http.StatusOK || gotPID != nil {
		t.Fatalf("missing pid: %d %s %v", missing.Code, missing.Body.String(), gotPID)
	}
	if !strings.Contains(missing.Body.String(), "没有进程号") {
		t.Fatalf("a refusal must say why: %s", missing.Body.String())
	}
	// A build without the hook must not look like a successful run.
	absent := fixtureAPI(t, 0)
	noHook := layoutCall(absent, "terminate_agent", `{"pid":4242,"agent_id":"codex"}`)
	if noHook.Code != http.StatusOK || !strings.Contains(noHook.Body.String(), "没有接入终止通道") {
		t.Fatalf("absent hook: %d %s", noHook.Code, noHook.Body.String())
	}
}

func TestExportOTLPMetricsCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	absent := layoutCall(api, "export_otlp_metrics", `{"endpoint":"http://127.0.0.1:4318/v1/metrics"}`)
	if absent.Code != http.StatusServiceUnavailable {
		t.Fatalf("absent: %d %s", absent.Code, absent.Body.String())
	}
	api.ExportOTLP = func(endpoint string) (otlp.Receipt, error) {
		if endpoint == "" {
			return otlp.Receipt{}, otlp.ErrInsecureTransport
		}
		return otlp.Receipt{Status: 200, BytesSent: 42, Metrics: []string{"agentisland.tokens.total"}}, nil
	}
	receipt := layoutCall(api, "export_otlp_metrics", `{"endpoint":"http://127.0.0.1:4318/v1/metrics"}`)
	if receipt.Code != http.StatusOK || !strings.Contains(receipt.Body.String(), "\"bytesSent\":42") {
		t.Fatalf("receipt: %d %s", receipt.Code, receipt.Body.String())
	}
	failure := layoutCall(api, "export_otlp_metrics", `{"endpoint":""}`)
	if failure.Code != http.StatusBadRequest || !strings.Contains(failure.Body.String(), "insecure_transport") {
		t.Fatalf("failure: %d %s", failure.Code, failure.Body.String())
	}
}

func TestTokenReportCommands(t *testing.T) {
	api := fixtureAPI(t, 0)
	if got := layoutCall(api, "token_report_csv", `{"range":"week"}`); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("absent: %d", got.Code)
	}
	var gotRange string
	api.TokenReportCSV = func(rangeValue string) report.Export {
		gotRange = rangeValue
		return report.Export{Filename: "AgentIsland_TokenReport_test.csv", Content: "\ufeffreport\n"}
	}
	api.TokenReportMarkdown = func(rangeValue string) report.Export {
		gotRange = rangeValue
		return report.Export{Filename: "AgentIsland_TokenReport_test.md", Content: "# report\n"}
	}
	if got := layoutCall(api, "token_report_csv", `{"range":"week"}`); got.Code != http.StatusOK || gotRange != "week" || !strings.Contains(got.Body.String(), "TokenReport_test.csv") {
		t.Fatalf("csv: %d %s range=%s", got.Code, got.Body.String(), gotRange)
	}
	if got := layoutCall(api, "token_report_markdown", `{"range":"nonsense"}`); got.Code != http.StatusOK || gotRange != "day" {
		t.Fatalf("markdown: %d %s range=%s", got.Code, got.Body.String(), gotRange)
	}
}

func TestRunSelftestCommand(t *testing.T) {
	api := fixtureAPI(t, 0)
	response := layoutCall(api, "run_selftest", "{}")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "\"checks\"") {
		t.Fatalf("selftest: %d %s", response.Code, response.Body.String())
	}
}

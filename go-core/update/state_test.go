package update

import (
	"errors"
	"strings"
	"testing"
)

func str(value string) *string { return &value }

func TestPromptAndSkipDecisions(t *testing.T) {
	skipped := "0.0.380"
	if !ShouldPromptUpdate("0.0.381", "0.0.380", nil) {
		t.Fatal("a newer version must be offered")
	}
	if ShouldPromptUpdate("0.0.380", "0.0.380", nil) {
		t.Fatal("same version must not be offered")
	}
	if ShouldPromptUpdate("0.0.379", "0.0.380", nil) {
		t.Fatal("a downgrade must not be offered")
	}
	if ShouldPromptUpdate("0.0.380", "0.0.380", &skipped) {
		t.Fatal("a skipped version must not be offered")
	}
	if !ShouldPromptUpdate("0.0.381", "0.0.380", &skipped) {
		t.Fatal("skipping one version must not silence the next one")
	}
	if ShouldPromptUpdate("nonsense", "0.0.380", nil) {
		t.Fatal("a malformed target must not be offered")
	}
	if CanSkipVersion("0.0.379", "0.0.380") {
		t.Fatal("an older version cannot be skipped")
	}
	if CanSkipVersion("0.0.380", "0.0.380") {
		t.Fatal("the current version cannot be skipped")
	}
	if !IsSkippedVersion("0.0.380", "0.0.379", &skipped) {
		t.Fatal("the skipped newer version must match")
	}
	if IsSkippedVersion("0.0.381", "0.0.379", &skipped) {
		t.Fatal("a different version must not be treated as skipped")
	}
}

func TestUpdaterReasonCollapsesToActionableCategories(t *testing.T) {
	cases := map[string]string{
		"signature mismatch": "更新包签名校验失败，已拒绝安装",
		"request timed out":  CheckTimeoutReason,
		"HTTP 404":           "更新清单不存在（可能尚未发布）",
		"dns lookup failed":  "网络不可用，无法连接更新服务",
		"weird":              "更新失败，请稍后重试",
	}
	for raw, want := range cases {
		if got := UpdaterReason(raw); got != want {
			t.Fatalf("%q -> %q, want %q", raw, got, want)
		}
	}
	if strings.Contains(UpdaterReason("GET https://example.test/x failed"), "https://") {
		t.Fatal("the raw error must not leak a URL into the UI")
	}
}

func TestInstallAndRestartStayBehindTheirPredecessors(t *testing.T) {
	state := &CommandState{}
	if err := state.BeginInstall(); err == nil || !strings.Contains(err.Error(), "请先检查") {
		t.Fatalf("install before check: %v", err)
	}
	if state.TakeRestart() {
		t.Fatal("restart before install must be refused")
	}
	if err := state.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	state.AbortCheck("connection reset")
	status, err := state.SessionStatus()
	if err != nil || status.Phase != "failed" {
		t.Fatalf("session after abort: %+v %v", status, err)
	}
	if status.Reason == nil || *status.Reason != "connection reset" {
		t.Fatalf("reason not kept: %+v", status)
	}
	if err := state.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	state.AbortCheck("更新包签名校验失败，已拒绝安装")
	status, _ = state.SessionStatus()
	if status.Phase != "rejected" {
		t.Fatalf("signature refusal phase: %+v", status)
	}
	if err := state.DismissRejection(); err != nil {
		t.Fatal(err)
	}
	if err := state.DismissRejection(); err == nil {
		t.Fatal("dismissing twice must be refused")
	}
}

func TestSkipPersistsOnlyTheVersionACheckOffered(t *testing.T) {
	state := &CommandState{}
	if _, err := state.SkipAvailableVersion(func(string) error { return nil }); err == nil || !strings.Contains(err.Error(), "请先检查") {
		t.Fatalf("skip before check: %v", err)
	}
	if err := state.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if err := state.FinishCheck(Status{CurrentVersion: "0.0.438", Skipped: true, Version: str("0.0.439")}); err != nil {
		t.Fatal(err)
	}
	if _, err := state.SkipAvailableVersion(func(string) error { return nil }); err == nil || !strings.Contains(err.Error(), "可跳过") {
		t.Fatalf("skip in skipped phase: %v", err)
	}
	if err := state.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if err := state.FinishCheck(Status{CurrentVersion: "0.0.438", Available: true, Version: str("0.0.439")}); err != nil {
		t.Fatal(err)
	}
	var persisted string
	got, err := state.SkipAvailableVersion(func(version string) error { persisted = version; return nil })
	if err != nil || got != "0.0.439" || persisted != "0.0.439" {
		t.Fatalf("skip: %q %v", got, err)
	}
	if err := state.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if err := state.FinishCheck(Status{CurrentVersion: "0.0.438", Available: true, Version: str("0.0.440")}); err != nil {
		t.Fatal(err)
	}
	storeErr := errors.New("无法保存更新设置，请检查磁盘空间或权限")
	if _, err := state.SkipAvailableVersion(func(string) error { return storeErr }); !errors.Is(err, storeErr) {
		t.Fatalf("persist failure must propagate: %v", err)
	}
	status, _ := state.SessionStatus()
	if status.Phase != "idle" {
		t.Fatalf("phase after failed persist: %+v", status) // Rust reports idle for Available too
	}
	if err := state.BeginInstall(); err != nil {
		t.Fatalf("install must still be possible: %v", err)
	}
}

func TestRestoreRefusesWhileAnOperationRuns(t *testing.T) {
	state := &CommandState{}
	if err := state.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if err := state.RestoreSkippedVersion(func() error { return nil }); err == nil || !strings.Contains(err.Error(), "完成后再恢复") {
		t.Fatalf("restore during check: %v", err)
	}
	if err := state.FinishCheck(Status{CurrentVersion: "0.0.438", Skipped: true, Version: str("0.0.439")}); err != nil {
		t.Fatal(err)
	}
	if err := state.RestoreSkippedVersion(func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	status, _ := state.SessionStatus()
	if status.Phase != "idle" || status.Reason != nil {
		t.Fatalf("phase after restore: %+v", status)
	}
}

func TestFinishCheckRequiresAnActiveCheck(t *testing.T) {
	state := &CommandState{}
	if err := state.FinishCheck(Status{CurrentVersion: "0.0.438"}); err == nil || !strings.Contains(err.Error(), "已失效") {
		t.Fatalf("finish without begin: %v", err)
	}
	if err := state.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if err := state.BeginCheck(); err == nil || !strings.Contains(err.Error(), "正在进行") {
		t.Fatalf("double check: %v", err)
	}
	if err := state.FinishCheck(Status{CurrentVersion: "0.0.438"}); err != nil {
		t.Fatal(err)
	}
	status, _ := state.SessionStatus()
	if status.Phase != "idle" {
		t.Fatalf("idle phase: %+v", status)
	}
	if err := state.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	if err := state.FinishInstall(nil); err == nil || !strings.Contains(err.Error(), "已失效") {
		t.Fatalf("finish install without installing: %v", err)
	}
}

func TestSessionStatusUsesTheWirePhaseNames(t *testing.T) {
	state := &CommandState{}
	if err := state.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	status, _ := state.SessionStatus()
	if status.Phase != "checking" {
		t.Fatalf("checking: %+v", status)
	}
	if err := state.FinishCheck(Status{CurrentVersion: "0.0.438", Available: true, Version: str("0.0.439")}); err != nil {
		t.Fatal(err)
	}
	if err := state.BeginInstall(); err != nil {
		t.Fatal(err)
	}
	status, _ = state.SessionStatus()
	if status.Phase != "downloading" {
		t.Fatalf("downloading: %+v", status)
	}
	if err := state.FinishInstall(errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	status, _ = state.SessionStatus()
	if status.Phase != "failed" || status.Reason == nil || *status.Reason != "boom" {
		t.Fatalf("failed: %+v", status)
	}
	if err := state.BeginCheck(); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
	if err := state.FinishCheck(Status{CurrentVersion: "0.0.438", Available: true, Version: str("0.0.440")}); err != nil {
		t.Fatal(err)
	}
	if err := state.BeginInstall(); err != nil {
		t.Fatal(err)
	}
	if err := state.FinishInstall(nil); err != nil {
		t.Fatal(err)
	}
	status, _ = state.SessionStatus()
	if status.Phase != "ready" {
		t.Fatalf("ready: %+v", status)
	}
	if !state.TakeRestart() {
		t.Fatal("restart must be taken once")
	}
	if state.TakeRestart() {
		t.Fatal("restart must be consumed")
	}
	status, _ = state.SessionStatus()
	if status.Phase != "idle" {
		t.Fatalf("idle after restart: %+v", status)
	}
}

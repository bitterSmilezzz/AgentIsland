package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentisland.local/core/gateway/config"
)

// /healthz 是运维唯一的健康探针，此前零测试、零调用：注册了处理器却没人打过。
// 它报的 status 是固定 "ok"，所以真正携带信息的是 ledger_ok——账本写不进去时
// 那个字段是 false，读者据此判断“记录是否还在落盘”。把这条写成断言，免得日后
// 有人把它改成恒 true、或者把没账本也报成健康。
func TestHealthEndpointReportsWhatTheServerActuallyHas(t *testing.T) {
	cfg := config.Default()
	s := newTestServer(t, cfg)
	handler := s.Handler()

	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("health status = %d", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	var body struct {
		Status        string `json:"status"`
		ConfigVersion int    `json:"config_version"`
		LedgerOK      bool   `json:"ledger_ok"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("health payload is not JSON: %v (%s)", err, recorder.Body.String())
	}
	// 账本在 New 里是必填的（nil 直接拒绝构造），所以这一位在当前构建里恒为 true；
	// 把它写成期望值是在记录「读者能从这一位看到的只有这个事实」，而不是给
	// 「账本坏了」造一个现在到不了的场景。真要能报 false，得先有一条
	// 「运行中途账本失效」的产品口径。
	if body.Status != "ok" || !body.LedgerOK {
		t.Errorf("health payload = %+v, want ok with the required ledger", body)
	}
	if body.ConfigVersion != cfg.SchemaVersion {
		t.Errorf("config_version = %d, want %d", body.ConfigVersion, cfg.SchemaVersion)
	}

	// 同一处理器挂在别的路径上必须 404：这条守卫在实现里，不能只靠路由表。
	other := httptest.NewRequest(http.MethodGet, "/health", nil)
	moved := httptest.NewRecorder()
	s.handleHealth(moved, other)
	if moved.Code != http.StatusNotFound {
		t.Errorf("a foreign path must be 404, got %d", moved.Code)
	}
}

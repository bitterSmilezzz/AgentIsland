package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentisland.local/core/remote"
	"agentisland.local/core/settings"
)

func TestRemoteStatusReadsSettingsWithoutSecretValue(t *testing.T) {
	// The away decision follows the machine's idle time, so it is injected
	// here: the native probe would make this gate pass only while nobody
	// touches the keyboard.
	idle := 600.0
	api := &API{Presence: func() remote.Presence {
		return remote.Presence{IdleSeconds: &idle}
	}}
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader("{\"cmd\":\"remote_status\",\"args\":{}}"))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("remote_status %d: %s", response.Code, response.Body.String())
	}
	var status remote.Status
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Kind != "ntfy" || status.Label == "" || status.SecretName != "remote.ntfy" {
		t.Fatalf("status: %+v", status)
	}
	if status.Readiness == nil || !status.AwayNow || len(status.Allows) != 8 || status.Limitations == "" {
		t.Fatalf("decision fields: %+v", status)
	}
	if strings.Contains(response.Body.String(), "password") || strings.Contains(response.Body.String(), "secretValue") {
		t.Fatalf("status leaked a credential field: %s", response.Body.String())
	}
}

func TestRemoteTestSendSharesRecentHistory(t *testing.T) {
	var posted atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.URL.Path != "/synthetic" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		posted.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	api := &API{SettingsDir: t.TempDir()}
	api.Now = func() time.Time { return time.Date(2026, 1, 5, 12, 0, 0, 0, time.FixedZone("fixture", 8*3600)) }
	cfg := settings.Default()
	cfg.RemoteChannels["ntfy"] = settings.ChannelConfig{TopicOrURL: server.URL + "/synthetic"}
	cfg.RemotePolicy.QuietStart, cfg.RemotePolicy.QuietEnd = "11:00", "13:00"
	store := settings.NewStore(api.SettingsDir)
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	handler := Handler(api)
	call := func(command string, target any) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"cmd": command, "args": map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), target) != nil {
			t.Fatalf("%s failed: %d %s", command, response.Code, response.Body.String())
		}
	}
	var text string
	call("remote_send_test", &text)
	if text != "未发：总开关未开" || posted.Load() != 0 {
		t.Fatalf("disabled test reached transport: %q %d", text, posted.Load())
	}
	cfg.RemotePolicy.MasterEnabled = true
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	call("remote_send_test", &text)
	if text != "平台已受理" || posted.Load() != 1 {
		t.Fatalf("manual send returned %q after %d posts", text, posted.Load())
	}
	var recent []remote.Attempt
	call("remote_recent", &recent)
	if len(recent) != 2 || !recent[0].Accepted || recent[0].Delivery != "accepted" || recent[1].Accepted {
		t.Fatalf("recent records: %+v", recent)
	}
	var status remote.Status
	call("remote_status", &status)
	if !status.QuietNow || status.Throttled != 0 {
		t.Fatalf("local quiet time or manual-send throttle: %+v", status)
	}
}

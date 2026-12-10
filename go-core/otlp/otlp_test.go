package otlp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExportPostsAggregatesWithoutAuthorization(t *testing.T) {
	var received []byte
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		authorization = request.Header.Get("Authorization")
		received, _ = io.ReadAll(request.Body)
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	receipt, err := Export(server.URL, Snapshot{TokensTotal: 1200, CostTotal: 0.42, AgentsRunning: 2, PendingEvents: 1}, time.UnixMilli(1781488800000))
	if err != nil {
		t.Fatal(err)
	}
	// The four base metrics must be present; a count would break every time one
	// is added, which says nothing about whether these four survived.
	required := []string{MetricTokens, MetricCost, MetricAgentsRunning, MetricPendingEvents}
	present := map[string]bool{}
	for _, name := range receipt.Metrics {
		present[name] = true
	}
	for _, name := range required {
		if !present[name] {
			t.Fatalf("base metric %q missing from receipt: %+v", name, receipt.Metrics)
		}
	}
	if receipt.Status != 200 || receipt.BytesSent == 0 || receipt.SentAuthorization {
		t.Fatalf("receipt: %+v", receipt)
	}
	if authorization != "" || len(received) == 0 {
		t.Fatalf("request: auth=%q body=%d", authorization, len(received))
	}
}

func TestEndpointRejectsInsecureRemote(t *testing.T) {
	if _, err := Endpoint("http://example.com/metrics"); !errors.Is(err, ErrInsecureTransport) {
		t.Fatalf("remote http: %v", err)
	}
	if _, err := Endpoint(""); !errors.Is(err, ErrInvalidAddress) {
		t.Fatalf("empty: %v", err)
	}
	if _, err := Endpoint("https://collector.example.com/v1/metrics"); err != nil {
		t.Fatalf("https: %v", err)
	}
}

func TestVersionFlowsIntoScope(t *testing.T) {
	var seen map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		_ = json.Unmarshal(body, &seen)
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	if _, err := Export(server.URL, Snapshot{Version: "9.9.9"}, time.UnixMilli(1781488800000)); err != nil {
		t.Fatal(err)
	}
	materials, _ := seen["resourceMetrics"].([]any)
	if len(materials) == 0 {
		t.Fatal("payload missing")
	}
	scopeMetrics, _ := materials[0].(map[string]any)["scopeMetrics"].([]any)
	scope, _ := scopeMetrics[0].(map[string]any)["scope"].(map[string]any)
	if scope["version"] != "9.9.9" {
		t.Fatalf("scope: %+v", scope)
	}
}

// 合计未知时不能发出 0：采集端会把「这台机器没查到用量」当成「确实花了 0」。
// 这条口径写在 CONTEXT「Token 数据覆盖」里，适用于所有对外表面。
func TestUnknownTotalsAreOmittedInsteadOfSentAsZero(t *testing.T) {
	post := func(t *testing.T, snapshot Snapshot) string {
		t.Helper()
		received := &bytes.Buffer{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received.Reset()
			_, _ = received.ReadFrom(r.Body)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(server.Close)
		if _, err := Export(server.URL, snapshot, time.UnixMilli(1781488800000)); err != nil {
			t.Fatalf("export: %v", err)
		}
		return received.String()
	}
	t.Run("measured zero stays visible", func(t *testing.T) {
		body := post(t, Snapshot{TokensTotal: 0, CostTotal: 0})
		if !strings.Contains(body, MetricTokens) || !strings.Contains(body, MetricCost) {
			t.Fatalf("a measured zero must still be exported: %s", body)
		}
	})
	t.Run("unknown totals are omitted", func(t *testing.T) {
		body := post(t, Snapshot{TotalsUnknown: true})
		if strings.Contains(body, MetricTokens) || strings.Contains(body, MetricCost) {
			t.Fatalf("an unknown total must not be sent as zero: %s", body)
		}
		if !strings.Contains(body, MetricAgentsRunning) {
			t.Fatalf("the remaining gauges must survive: %s", body)
		}
	})
	t.Run("a known total keeps its value", func(t *testing.T) {
		body := post(t, Snapshot{TokensTotal: 1200, CostTotal: 0.42})
		if !strings.Contains(body, MetricTokens) || !strings.Contains(body, MetricCost) {
			t.Fatalf("a known total must be exported: %s", body)
		}
	})
}

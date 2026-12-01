package otlp

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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

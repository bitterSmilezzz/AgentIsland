package otlp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	MetricTokens        = "agentisland.tokens.total"
	MetricCost          = "agentisland.cost.total"
	MetricAgentsRunning = "agentisland.agents.running"
	MetricPendingEvents = "agentisland.notifications.pending"
)

type Snapshot struct {
	TokensTotal   int64   `json:"tokens_total"`
	CostTotal     float64 `json:"cost_total"`
	AgentsRunning uint32  `json:"agents_running"`
	PendingEvents int     `json:"pending_events"`
	Version       string  `json:"version"`
	// Gateway carries the request-side readings. It is a pointer so a caller
	// that only knows the four above does not export invented zeros for it.
	Gateway *GatewaySnapshot `json:"gateway,omitempty"`
}

type Receipt struct {
	Status            uint16   `json:"status"`
	ContentType       string   `json:"contentType"`
	BytesSent         int      `json:"bytesSent"`
	Metrics           []string `json:"metrics"`
	SentAuthorization bool     `json:"sentAuthorization"`
}

func (s Snapshot) payload(now time.Time) map[string]any {
	nanos := fmt.Sprintf("%d", now.UnixMilli()*1_000_000)
	gauge := func(name, unit string, value any) map[string]any {
		return map[string]any{"name": name, "unit": unit, "gauge": map[string]any{"dataPoints": []any{map[string]any{"asDouble": value, "timeUnixNano": nanos}}}}
	}
	metrics := []any{
		gauge(MetricTokens, "1", s.TokensTotal),
		gauge(MetricCost, "USD", s.CostTotal),
		gauge(MetricAgentsRunning, "1", s.AgentsRunning),
		gauge(MetricPendingEvents, "1", s.PendingEvents),
	}
	if s.Gateway != nil {
		metrics = append(metrics, s.Gateway.Metrics(nanos)...)
	}
	attributes := []any{
		map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "agentisland"}},
		map[string]any{"key": "telemetry.sdk.language", "value": map[string]any{"stringValue": "go"}},
	}
	version := s.Version
	if version == "" {
		version = "dev"
	}
	scope := map[string]any{"name": "agentisland", "version": version}
	scopeMetrics := []any{map[string]any{"scope": scope, "metrics": metrics}}
	resource := map[string]any{"attributes": attributes}
	resourceMetrics := []any{map[string]any{"resource": resource, "scopeMetrics": scopeMetrics}}
	return map[string]any{"resourceMetrics": resourceMetrics}

}

func metricNames(payload map[string]any) []string {
	result := []string{}
	root, _ := payload["resourceMetrics"].([]any)
	for _, item := range root {
		entry, _ := item.(map[string]any)
		scopes, _ := entry["scopeMetrics"].([]any)
		for _, scope := range scopes {
			scopeMap, _ := scope.(map[string]any)
			metrics, _ := scopeMap["metrics"].([]any)
			for _, metric := range metrics {
				metricMap, _ := metric.(map[string]any)
				if name, ok := metricMap["name"].(string); ok {
					result = append(result, name)
				}
			}
		}
	}
	return result
}

var ErrInvalidAddress = errors.New("invalid_address")
var ErrInsecureTransport = errors.New("insecure_transport")
var ErrUnavailable = errors.New("unavailable")
var ErrInvalidJson = errors.New("invalid_json")
var ErrHttpStatus = errors.New("http_status")

func Endpoint(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\t") {
		return nil, ErrInvalidAddress
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil {
		return nil, ErrInvalidAddress
	}
	host := strings.ToLower(parsed.Hostname())
	if parsed.Scheme != "https" {
		if parsed.Scheme != "http" {
			return nil, ErrInvalidAddress
		}
		if host != "127.0.0.1" && host != "::1" && host != "localhost" {
			return nil, ErrInsecureTransport
		}
	}
	return parsed, nil
}

func Export(raw string, snapshot Snapshot, now time.Time) (Receipt, error) {
	target, err := Endpoint(raw)
	if err != nil {
		return Receipt{}, err
	}
	payload := snapshot.payload(now)
	encoded, err := json.Marshal(payload)
	if err != nil {
		return Receipt{}, ErrInvalidJson
	}
	client := &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(request *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	request, err := http.NewRequest(http.MethodPost, target.String(), bytes.NewReader(encoded))
	if err != nil {
		return Receipt{}, ErrInvalidAddress
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return Receipt{}, ErrUnavailable
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		return Receipt{}, ErrUnavailable
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return Receipt{}, fmt.Errorf("%w:%d", ErrHttpStatus, response.StatusCode)
	}
	return Receipt{Status: uint16(response.StatusCode), ContentType: "application/json", BytesSent: len(encoded), Metrics: metricNames(payload), SentAuthorization: false}, nil
}

var _ = net.IPv4len

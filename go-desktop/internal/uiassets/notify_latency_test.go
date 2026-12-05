package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/events"
)

// notifyOnce drives one real /api/invoke notify_external call through the same
// handler the desktop serves, so the measurement is exercised on the path the
// requirement names rather than on a helper that merely looks like it.
func notifyOnce(t *testing.T, api *API, id string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"cmd": "notify_external", "args": map[string]any{
		"agent": "codex", "kind": "attention", "message": "需要确认 " + id, "detail": "详情",
	}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	return response
}

// TestNotifyIntakeLatencyStaysUnknownUntilTheSampleSetIsEnough pins the honest
// half: a p95 read off a handful of events is not a p95, and reporting zero would
// look like a measurement that passed.
func TestNotifyIntakeLatencyStaysUnknownUntilTheSampleSetIsEnough(t *testing.T) {
	latency := &NotifyIntakeLatency{}
	if _, samples, known := latency.Report(); known || samples != 0 {
		t.Fatalf("an empty window reported known=%v samples=%d", known, samples)
	}
	for i := 0; i < minNotifyLatencySamples-1; i++ {
		latency.Observe(time.Millisecond)
	}
	if _, samples, known := latency.Report(); known || samples != minNotifyLatencySamples-1 {
		t.Fatalf("one short of the minimum reported known=%v samples=%d", known, samples)
	}
	latency.Observe(time.Millisecond)
	if _, samples, known := latency.Report(); !known || samples != minNotifyLatencySamples {
		t.Fatalf("at the minimum it must be known: known=%v samples=%d", known, samples)
	}
}

// TestNotifyIntakeLatencyReadsNearestRankP95 pins the percentile itself. The
// values are chosen so any other convention (mean, max, or a 0.95 index without
// rounding up) lands on a different number.
func TestNotifyIntakeLatencyReadsNearestRankP95(t *testing.T) {
	latency := &NotifyIntakeLatency{}
	// 20 samples of 1ms..20ms: nearest-rank p95 is rank 19 -> 19ms.
	for i := 1; i <= 20; i++ {
		latency.Observe(time.Duration(i) * time.Millisecond)
	}
	got, samples, known := latency.Report()
	if !known || samples != 20 {
		t.Fatalf("known=%v samples=%d", known, samples)
	}
	if got != 19*time.Millisecond {
		t.Fatalf("p95 = %v, want 19ms (nearest-rank of 1..20)", got)
	}
}

// TestNotifyIntakeLatencyDropsOnlyBackwardsSamples pins that a clock that ran
// backwards cannot drag the percentile down, while a zero stays counted.
func TestNotifyIntakeLatencyDropsOnlyBackwardsSamples(t *testing.T) {
	latency := &NotifyIntakeLatency{}
	latency.Observe(-time.Second)
	if _, samples, _ := latency.Report(); samples != 0 {
		t.Fatalf("a negative sample was counted: samples=%d", samples)
	}
	latency.Observe(0)
	if _, samples, _ := latency.Report(); samples != 1 {
		t.Fatalf("a zero sample was dropped: samples=%d", samples)
	}
}

// TestNotifyIntakeLatencyIsMeasuredOnTheRealInvokePath is the end-to-end half:
// the same HTTP handler the desktop serves must produce samples, and a refused
// notification must not. Without this the counter could be wired to nothing.
func TestNotifyIntakeLatencyIsMeasuredOnTheRealInvokePath(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TaskEvents = events.NewQueue()
	api.NotifyLatency = &NotifyIntakeLatency{}
	for i := 0; i < minNotifyLatencySamples; i++ {
		response := notifyOnce(t, api, "intake")
		if response.Code != http.StatusOK {
			t.Fatalf("notify %d: %d %s", i, response.Code, response.Body.String())
		}
	}
	p95, samples, known := api.NotifyLatency.Report()
	if !known {
		t.Fatalf("the real invoke path produced no usable sample set: samples=%d", samples)
	}
	if samples != minNotifyLatencySamples {
		t.Fatalf("samples=%d, want %d straight through the handler", samples, minNotifyLatencySamples)
	}
	if p95 < 0 {
		t.Fatalf("p95 = %v over %d real handler calls", p95, samples)
	}
	// A zero p95 is a real measurement, not a missing one: Windows' timer
	// granularity can put all twenty calls inside one tick, and refusing zero here
	// made the native run fail on the platform with the coarsest clock. What must
	// not be zero is the sample count, which is asserted above.
}

// TestNotifyIntakeLatencyIgnoresARefusedNotification pins the boundary: a
// notification the product rejects never entered the queue, so counting its
// acceptance time would inflate the measurement with work that did not happen.
func TestNotifyIntakeLatencyIgnoresARefusedNotification(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TaskEvents = events.NewQueue()
	api.NotifyLatency = &NotifyIntakeLatency{}
	// "nobody" is not a registered profile: the product answers false and pushes
	// nothing.
	body := `{"cmd":"notify_external","args":{"agent":"nobody","kind":"attention","message":"x","detail":""}}`
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	if _, samples, _ := api.NotifyLatency.Report(); samples != 0 {
		t.Fatalf("a refused notification produced %d samples", samples)
	}
}

package uiassets

import (
	"encoding/json"
	"io"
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
func notifyOnce(t *testing.T, api *API, id string, beforeRead func()) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"cmd": "notify_external", "args": map[string]any{
		"agent": "codex", "kind": "attention", "message": "需要确认 " + id, "detail": "详情",
	}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/invoke", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	request.Body = &notifyIntakeBody{ReadCloser: request.Body, beforeRead: beforeRead}
	response := httptest.NewRecorder()
	Handler(api).ServeHTTP(response, request)
	return response
}

// Advance the test clock once when the handler starts to read the body.
type notifyIntakeBody struct {
	io.ReadCloser
	beforeRead func()
}

func (b *notifyIntakeBody) Read(p []byte) (int, error) {
	if b.beforeRead != nil {
		b.beforeRead()
		b.beforeRead = nil
	}
	return b.ReadCloser.Read(p)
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

// TestNotifyIntakeLatencyWindowStaysBounded pins the cap. The sample slice lives
// for the life of the app, so without a bound it grows with every notification
// the process ever accepts -- a slow leak with no reading that would reveal it,
// because Report only ever looks at the newest samples. Nothing asserted the
// cap: removing it kept the package green, since every other case observes far
// fewer than notifyLatencyWindow samples.
func TestNotifyIntakeLatencyWindowStaysBounded(t *testing.T) {
	latency := &NotifyIntakeLatency{}
	for i := 0; i < notifyLatencyWindow+25; i++ {
		latency.Observe(time.Duration(i) * time.Microsecond)
	}
	_, samples, known := latency.Report()
	if !known || samples != notifyLatencyWindow {
		t.Fatalf("the window must stop at %d samples: known=%v samples=%d", notifyLatencyWindow, known, samples)
	}
	// The samples that survive are the newest ones: the cap is a sliding window,
	// not a "stop recording" switch. The oldest 25 are dropped, so the smallest
	// remaining sample is 25us and the p95 still comes from the newest end.
	latency.mu.Lock()
	oldest := latency.samples[0]
	latency.mu.Unlock()
	if oldest != 25*time.Microsecond {
		t.Fatalf("the window must drop the oldest samples: oldest kept = %v, want 25us", oldest)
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
	clock := time.Unix(1_700_000_000, 0)
	api.Now = func() time.Time { return clock }
	const limit = time.Second
	for i := 0; i < minNotifyLatencySamples; i++ {
		cost := limit
		if i == minNotifyLatencySamples-1 {
			cost = 2 * limit
		}
		response := notifyOnce(t, api, "intake", func() { clock = clock.Add(cost) })
		if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "true" {
			t.Fatalf("notify %d: %d %s", i, response.Code, response.Body.String())
		}
	}
	latest, pending, _ := api.TaskEvents.Snapshot()
	if latest == nil || pending != minNotifyLatencySamples-1 {
		t.Fatalf("expected %d distinct queued events, got %d pending", minNotifyLatencySamples, pending)
	}
	p95, samples, known := api.NotifyLatency.Report()
	if !known || samples != minNotifyLatencySamples {
		t.Fatalf("known=%v samples=%d, want %d HTTP samples", known, samples, minNotifyLatencySamples)
	}
	if p95 != limit {
		t.Fatalf("p95 = %v, want %v including HTTP body reads", p95, limit)
	}
}

func TestNotifyIntakeLatencyCountsDistinctSameTickNotifications(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.TaskEvents = events.NewQueue()
	api.NotifyLatency = &NotifyIntakeLatency{}
	fixed := time.Unix(1_700_000_000, 0)
	api.Now = func() time.Time { return fixed }
	for _, message := range []string{"first", "second"} {
		response := notifyOnce(t, api, message, nil)
		if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "true" {
			t.Fatalf("notify %s: %d %s", message, response.Code, response.Body.String())
		}
	}
	first, pending, _ := api.TaskEvents.Snapshot()
	if first == nil || pending != 1 {
		t.Fatalf("expected two separately queued events at the same instant, got %d pending", pending)
	}
	api.TaskEvents.Ack()
	second, _, _ := api.TaskEvents.Snapshot()
	if second == nil || second.ID == first.ID {
		t.Fatal("separately submitted events must have independent identities")
	}
	if _, samples, _ := api.NotifyLatency.Report(); samples != 2 {
		t.Fatalf("expected two intake samples, got %d", samples)
	}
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

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// TestCacheHitRecordsAvoidedUsage pins the loop that makes savings computable:
// the answer is stored with its usage, and a hit writes that usage into the
// journal. Without it a savings figure would have to be invented from the
// reply bytes.
func TestCacheHitRecordsAvoidedUsage(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20}}`)
	}))
	t.Cleanup(up.Close)
	cfg := testConfig(up.URL)
	cfg.Cache = config.Cache{Enabled: true, MaxEntries: 8, MaxAnswerBytes: 1 << 20}
	s := newTestServer(t, cfg)
	request := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	for i := 0; i < 2; i++ {
		recorder := httptest.NewRecorder()
		s.Handler().ServeHTTP(recorder, req(request))
		if recorder.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, recorder.Code)
		}
	}
	entries, err := s.ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	var savings gateway.CacheSavings
	for _, entry := range entries {
		savings.Add(entry.Upstream, string(entry.Status), entry.Usage)
	}
	if savings.Hits != 1 || savings.Misses != 1 {
		t.Fatalf("one miss and one hit: %+v", savings)
	}
	if savings.Unrecorded != 0 {
		t.Fatalf("the hit's usage was not recorded: %+v", savings)
	}
	if savings.Usage["input"] != 100 || savings.Usage["output"] != 20 {
		t.Fatalf("the avoided usage is wrong: %+v", savings.Usage)
	}
}

// TestCacheHitWithoutUsageStaysUnrecorded keeps an answer that carried no
// usage from being counted as a zero saving.
func TestCacheHitWithoutUsageStaysUnrecorded(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[]}`)
	}))
	t.Cleanup(up.Close)
	cfg := testConfig(up.URL)
	cfg.Cache = config.Cache{Enabled: true, MaxEntries: 8, MaxAnswerBytes: 1 << 20}
	s := newTestServer(t, cfg)
	request := `{"model":"m","messages":[]}`
	for i := 0; i < 2; i++ {
		s.Handler().ServeHTTP(httptest.NewRecorder(), req(request))
	}
	entries, err := s.ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	var savings gateway.CacheSavings
	for _, entry := range entries {
		savings.Add(entry.Upstream, string(entry.Status), entry.Usage)
	}
	if savings.Hits != 1 {
		t.Fatalf("one hit expected: %+v", savings)
	}
	if savings.Unrecorded != 1 || len(savings.Usage) != 0 {
		t.Fatalf("an unmeasured saving must not look like zero: %+v", savings)
	}
}

var _ = json.Marshal
var _ = ledger.StatusOK

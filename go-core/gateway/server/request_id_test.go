package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// TestRequestIDLinksEveryAttemptOfOneClientRequest pins the link a reader needs:
// a failover is one request with two attempts, told apart by the record ids.
// Without RequestID the two lines are indistinguishable from two clients.
func TestRequestIDLinksEveryAttemptOfOneClientRequest(t *testing.T) {
	broken := probeWithHandler(t, "broken", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream exploded", http.StatusServiceUnavailable)
	})
	healthy := newProbe(t, "healthy", 4, 2)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{broken, healthy}, gateway.StrategyOrder))
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("the failover must succeed: %d %q", w.Code, w.Body.String())
	}
	entries := reconcile(t, s)
	if len(entries) != 2 {
		t.Fatalf("each attempt keeps its own record: %+v", entries)
	}
	if entries[0].RequestID == "" || entries[0].Attempt != 1 || entries[1].Attempt != 2 {
		t.Fatalf("ordinals must be one-based and visible: %+v", entries)
	}
	if entries[1].RequestID != entries[0].RequestID {
		t.Fatalf("both attempts belong to one request: %q vs %q", entries[0].RequestID, entries[1].RequestID)
	}
	if entries[0].ID == entries[1].ID {
		t.Fatalf("record ids must stay unique or the results would overwrite: %+v", entries)
	}
}

// TestRequestIDsSeparateTwoClients keeps the other direction honest: a second
// request must not inherit the first request's id.
func TestRequestIDsSeparateTwoClients(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	for i := 0; i < 2; i++ {
		if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	entries := reconcile(t, s)
	if len(entries) != 2 {
		t.Fatalf("two records: %+v", entries)
	}
	for _, entry := range entries {
		if entry.RequestID == "" {
			t.Fatalf("every new record must carry its request id: %+v", entry)
		}
	}
	if entries[0].RequestID == entries[1].RequestID {
		t.Fatalf("two clients are two requests: %+v", entries)
	}
}

// TestRequestIDMarksCacheHitAsTheSameRequest pins the identity a reader needs
// when a request falls over and then hits: the attempt record and the cache
// record name one request, so the pair counts once instead of twice.
func TestRequestIDMarksCacheHitAsTheSameRequest(t *testing.T) {
	upstreams := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer upstreams.Close()
	cfg := testConfig(upstreams.URL)
	cfg.Cache = config.Cache{Enabled: true, MaxEntries: 8, MaxAnswerBytes: 1 << 20}
	s := newTestServer(t, cfg)
	for i := 0; i < 2; i++ {
		if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	entries := reconcile(t, s)
	if len(entries) != 2 {
		t.Fatalf("one miss and one hit: %+v", entries)
	}
	// Two clients are two requests even though the second was served from cache.
	if entries[0].RequestID == entries[1].RequestID {
		t.Fatalf("each client request keeps its own identity: %+v", entries)
	}
	if entries[1].Attempt != 0 {
		t.Fatalf("the cache record claims no upstream attempt: %+v", entries[1])
	}
	// The cache record carries two identities that must not be confused: ID
	// names the answer (so a repeat hit replaces instead of adding the avoided
	// usage), RequestID names the client request that was served.
	if entries[1].ID == entries[1].RequestID {
		t.Fatalf("the answer identity and the request identity are different facts: %+v", entries[1])
	}
	counts := ledger.CountRequests(entries)
	if counts.RecordedRequests != 2 || counts.RecordedAttempts != 1 || counts.UnlinkedEntries != 0 {
		t.Fatalf("two served requests, one upstream call: %+v", counts)
	}
}

// TestCacheHitDoesNotProduceAnUpstreamAttempt pins the cache boundary: a
// served-from-cache request has one record, and that record claims zero
// upstream attempts rather than one.
func TestCacheHitDoesNotProduceAnUpstreamAttempt(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer up.Close()
	cfg := testConfig(up.URL)
	cfg.Cache = config.Cache{Enabled: true, MaxEntries: 8, MaxAnswerBytes: 1 << 20}
	s := newTestServer(t, cfg)
	for i := 0; i < 2; i++ {
		if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	entries := reconcile(t, s)
	if len(entries) != 2 {
		t.Fatalf("one upstream record plus one cache record: %+v", entries)
	}
	if !gateway.IsCacheHit(entries[1].Upstream) || entries[1].RequestID == "" {
		t.Fatalf("the cache response must be its own request: %+v", entries[1])
	}
	if entries[1].Attempt != 0 {
		t.Fatalf("a cache response made no upstream attempt: %+v", entries[1])
	}
}

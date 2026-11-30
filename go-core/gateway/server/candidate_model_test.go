package server

import (
	"net/http"
	"strings"
	"testing"

	"agentisland.local/core/gateway/config"
)

// TestCandidateModelOverrideReachesTheUpstream pins the point of the field: a
// route is one client-visible name, but the upstreams behind it often spell that
// model differently. Without the override every member must accept the route name
// exactly, which is a real configuration that cannot be expressed today.
func TestCandidateModelOverrideReachesTheUpstream(t *testing.T) {
	up, seen := upstreamRecorder(t)
	cfg := testConfig(up.URL)
	cfg.Routes[0].Candidates = []config.CandidateAttributes{{Name: "up", Model: "vendor-pinned-1"}}
	s := newTestServer(t, cfg)
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("the request must pass: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("exactly one upstream request: %d", len(*seen))
	}
	forwarded := (*seen)[0]
	if !strings.Contains(forwarded, `"model":"vendor-pinned-1"`) {
		t.Fatalf("the upstream must receive its own spelling: %s", forwarded)
	}
	if strings.Contains(forwarded, `"model":"m"`) {
		t.Fatalf("the route name must not travel when a member declares its own: %s", forwarded)
	}
	// The ledger keeps the route model: that is what the price table prices, and
	// an invoice keyed on the upstream spelling would not match a price list.
	entries := reconcile(t, s)
	if len(entries) != 1 {
		t.Fatalf("exactly one record: %+v", entries)
	}
	if entries[0].Model != "m" {
		t.Fatalf("the ledger must record the route model: %q", entries[0].Model)
	}
}

// TestCandidateModelOverrideKeepsTheDefaultWhenAbsent pins the compatibility
// rule: a route with no override behaves exactly as before.
func TestCandidateModelOverrideKeepsTheDefaultWhenAbsent(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, testConfig(up.URL))
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("the request must pass: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains((*seen)[0], `"model":"m"`) {
		t.Fatalf("without an override the route model is sent: %s", (*seen)[0])
	}
}

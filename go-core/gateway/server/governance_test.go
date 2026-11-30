package server

import (
	"net/http"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
)

// governConfig builds a config with the governance plane at the given state.
func governConfig(upstreamURL string, enabled bool, stages []gateway.StageConfig) config.Config {
	c := testConfig(upstreamURL)
	c.Governance = gateway.Governance{Enabled: enabled, Stages: stages}
	return c
}

// TestGovernanceOffRunsNothing is the acceptance the batch is written around:
// with the dial off, the same declaration changes nothing and the request
// reaches the upstream untouched.
func TestGovernanceOffRunsNothing(t *testing.T) {
	up, seen := upstreamRecorder(t)
	stages := []gateway.StageConfig{{Name: "deny-m", Point: gateway.StageRequest, Kind: gateway.KindDeny, Pattern: "m"}}
	s := newTestServer(t, governConfig(up.URL, false, stages))
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("a disabled plane must not deny: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("the request must reach the upstream: %d", len(*seen))
	}
}

// TestGovernanceOnRefusesBeforeSending is the other half of the same evidence:
// the identical declaration, switched on, denies and stops the request.
func TestGovernanceOnRefusesBeforeSending(t *testing.T) {
	up, seen := upstreamRecorder(t)
	stages := []gateway.StageConfig{{Name: "deny-m", Point: gateway.StageRequest, Kind: gateway.KindDeny, Pattern: "m"}}
	s := newTestServer(t, governConfig(up.URL, true, stages))
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "deny-m") {
		t.Fatalf("governance must refuse and name the stage: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 0 {
		t.Fatalf("a refused request must not reach the upstream: %d", len(*seen))
	}
	if entries := reconcile(t, s); len(entries) != 0 {
		t.Fatalf("a refused request writes no ledger entry: %+v", entries)
	}
}

// TestGovernanceEntryCheckIsItsOwnGuard pins the ingress check as its own
// guard, not just a restatement of ActiveStages: a helper that hands the server
// a stage list while the dial is off must still be refused at the entry.
//
// Two defences exist on purpose (the dial decides at load, the entry decides at
// request time), so removing either one alone is only detectable by a test that
// reaches the entry directly.
func TestGovernanceEntryCheckIsItsOwnGuard(t *testing.T) {
	up, seen := upstreamRecorder(t)
	cfg := governConfig(up.URL, false, nil)
	s := newTestServer(t, cfg)
	// Inject the stages without turning the plane on: the load-time path would
	// never produce this state, and the ingress must not honour it.
	s.stages = []gateway.StageConfig{{Name: "deny-m", Point: gateway.StageRequest, Kind: gateway.KindDeny, Pattern: "m"}}
	if decision := s.govern(gateway.StageRequest, "m", 0); decision.Denied {
		t.Fatal("the ingress must not run stages while the plane is off")
	}
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("the request must pass: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("the request must reach the upstream: %d", len(*seen))
	}
}

// TestGovernanceDefaultIsOff pins the default: a config that never mentions
// governance must not run anything.
func TestGovernanceDefaultIsOff(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, testConfig(up.URL))
	if len(s.stages) != 0 {
		t.Fatalf("the default must be off: %+v", s.stages)
	}
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK || len(*seen) != 1 {
		t.Fatalf("a default config must pass through: %d %d", w.Code, len(*seen))
	}
}

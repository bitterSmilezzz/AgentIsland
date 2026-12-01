package uiassets

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/settings"
)

// TestGatewayLedgerKeepsUnconfiguredApartFromEmpty is the rule the whole view
// exists for: "no gateway connected" and "connected gateway with nothing
// served" are different answers, and neither may read as zero spend.
func TestGatewayLedgerKeepsUnconfiguredApartFromEmpty(t *testing.T) {
	if view := ReadGatewayLedger(""); view.Configured || view.Entries != 0 || view.Requests != 0 || view.Reason != "" {
		t.Fatalf("an undeclared directory is not configured and has no reason: %+v", view)
	}
	// A configured directory that holds no journal is configured-but-missing,
	// not empty: the two call for different UI copy.
	missing := ReadGatewayLedger(t.TempDir())
	if !missing.Configured || missing.Reason == "" || missing.Entries != 0 {
		t.Fatalf("a missing journal must be named, not reported as empty: %+v", missing)
	}
}

// TestGatewayLedgerReadsTheJournalWithoutCreatingIt pins both the numbers and
// the side effect: a diagnostic must not create the directory it was asked
// about, because creating one makes the next read look like a real journal.
func TestGatewayLedgerReadsTheJournalWithoutCreatingIt(t *testing.T) {
	dir := t.TempDir()
	// Two records of one request, plus one legacy record with no request id.
	journal, err := ledger.New(filepath.Join(dir, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	const requestID = "req-1"
	for attempt, status := range []ledger.Status{ledger.StatusFailed, ledger.StatusOK} {
		id := ledger.NewID(requestID, string(rune('1'+attempt)))
		if err := journal.WriteIntent(ledger.Intent{ID: id, RequestID: requestID, Attempt: attempt + 1, AtMS: 1, Token: "local", Model: "m", Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: status, DurationMS: 10}); err != nil {
			t.Fatal(err)
		}
	}
	legacy := ledger.NewID("legacy")
	if err := journal.WriteIntent(ledger.Intent{ID: legacy, AtMS: 1, Token: "local", Model: "m", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: legacy, Status: ledger.StatusOK, DurationMS: 5}); err != nil {
		t.Fatal(err)
	}

	view := ReadGatewayLedger(dir)
	if !view.Configured || view.Reason != "" {
		t.Fatalf("a readable journal must not carry a reason: %+v", view)
	}
	if view.Entries != 3 || view.Requests != 1 || view.Attempts != 2 || view.Unlinked != 1 {
		t.Fatalf("the counters must come from the ledger: %+v", view)
	}

	// A directory with no journal: reading it must leave it untouched.
	empty := t.TempDir()
	before, _ := os.ReadDir(empty)
	if got := ReadGatewayLedger(empty); got.Configured == false || got.Reason == "" {
		t.Fatalf("an empty directory has no journal: %+v", got)
	}
	after, _ := os.ReadDir(empty)
	if len(after) != len(before) {
		t.Fatalf("the view created files: before=%d after=%d", len(before), len(after))
	}
}

// TestGatewayLedgerCommandReadsTheSetting pins the wiring: the declared setting
// is what the command reads, and an undeclared one answers "not configured"
// rather than an error the UI would have to interpret as success.
func TestGatewayLedgerCommandReadsTheSetting(t *testing.T) {
	api := fixtureAPI(t, 0)
	body := layoutCall(api, "get_gateway_ledger", "{}")
	if body.Code != http.StatusOK {
		t.Fatalf("status: %d %s", body.Code, body.Body.String())
	}
	var view GatewayLedger
	if err := json.Unmarshal(body.Body.Bytes(), &view); err != nil {
		t.Fatalf("not JSON: %v %s", err, body.Body.String())
	}
	if view.Configured {
		t.Fatalf("nothing declared yet: %+v", view)
	}
	if err := settings.NewStore(api.SettingsDir).Save(settings.Settings{GatewayStateDir: "/tmp/not-a-gateway"}); err != nil {
		t.Fatal(err)
	}
	body = layoutCall(api, "get_gateway_ledger", "{}")
	if err := json.Unmarshal(body.Body.Bytes(), &view); err != nil {
		t.Fatalf("not JSON: %v %s", err, body.Body.String())
	}
	if !view.Configured || view.Dir != "/tmp/not-a-gateway" || view.Reason == "" {
		t.Fatalf("the declared directory must travel with the answer: %+v", view)
	}
	_ = gateway.CacheUpstreamSentinel
}

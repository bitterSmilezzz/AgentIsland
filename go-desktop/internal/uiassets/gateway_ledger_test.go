package uiassets

import (
	"agentisland.local/core/gateway/billing"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/settings"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestGatewayLedgerKeepsUnconfiguredApartFromEmpty is the rule the whole view
// exists for: "no gateway connected" and "connected gateway with nothing
// served" are different answers, and neither may read as zero spend.
func TestGatewayLedgerKeepsUnconfiguredApartFromEmpty(t *testing.T) {
	if view := ReadGatewayLedger("", ""); view.Configured || view.Entries != 0 || view.Requests != 0 || view.Reason != "" {
		t.Fatalf("an undeclared directory is not configured and has no reason: %+v", view)
	}
	// A configured directory that holds no journal is configured-but-missing,
	// not empty: the two call for different UI copy.
	missing := ReadGatewayLedger(t.TempDir(), "")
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
		if err := journal.WriteIntent(ledger.Intent{ID: id, RequestID: requestID, Attempt: attempt + 1, AtMS: 1, Token: "local", Model: "m", Upstream: "up", Account: "team-a"}); err != nil {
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

	view := ReadGatewayLedger(dir, "")
	if !view.Configured || view.Reason != "" {
		t.Fatalf("a readable journal must not carry a reason: %+v", view)
	}
	if view.Entries != 3 || view.Requests != 1 || view.Attempts != 2 || view.Unlinked != 1 {
		t.Fatalf("the counters must come from the ledger: %+v", view)
	}
	if len(view.Accounts) != 2 {
		t.Fatalf("labelled and unlabelled stay visible: %+v", view.Accounts)
	}
	if view.Accounts[0].Name != ledger.UnassignedAccount || view.Accounts[0].Records != 1 || view.Accounts[1].Name != "team-a" || view.Accounts[1].Records != 2 {
		t.Fatalf("accounts must group frozen labels: %+v", view.Accounts)
	}
	if len(view.Models) != 1 || view.Models[0].Name != "m" || view.Models[0].Records != 3 {
		t.Fatalf("models must group route names: %+v", view.Models)
	}

	// A directory with no journal: reading it must leave it untouched.
	empty := t.TempDir()
	before, _ := os.ReadDir(empty)
	if got := ReadGatewayLedger(empty, ""); got.Configured == false || got.Reason == "" {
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
	dir := filepath.Join(t.TempDir(), "missing")
	if err := settings.NewStore(api.SettingsDir).Save(settings.Settings{GatewayStateDir: dir}); err != nil {
		t.Fatal(err)
	}
	body = layoutCall(api, "get_gateway_ledger", "{}")
	if err := json.Unmarshal(body.Body.Bytes(), &view); err != nil {
		t.Fatalf("not JSON: %v %s", err, body.Body.String())
	}
	if !view.Configured || view.Dir != dir || view.Reason == "" {
		t.Fatalf("the declared directory must travel with the answer: %+v", view)
	}
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(body.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"configured", "dir", "entries", "requests", "attempts", "unlinked", "reason", "accounts", "models"} {
		if _, ok := wire[key]; !ok {
			t.Fatalf("the browser's exact JSON key %q is missing: %s", key, body.Body)
		}
	}
}

// TestGatewayLedgerCountsAreNamedRecords pins the naming of the breakdown
// counts. They count ledger records, not intents: one request can leave
// several records, and a field called "intents" promised a number the ledger
// does not keep. The browser reads the same key, so the name is a contract.
func TestGatewayLedgerCountsAreNamedRecords(t *testing.T) {
	api := fixtureAPI(t, 0)
	dir := filepath.Join(t.TempDir(), "state")
	journal, err := ledger.New(filepath.Join(dir, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	id := ledger.NewID("named", "1")
	if err := journal.WriteIntent(ledger.Intent{ID: id, RequestID: "named", Attempt: 1, AtMS: 1, Token: "local", Model: "m", Upstream: "up", Account: "team-a"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: 5}); err != nil {
		t.Fatal(err)
	}
	if err := settings.NewStore(api.SettingsDir).Save(settings.Settings{GatewayStateDir: dir}); err != nil {
		t.Fatal(err)
	}
	body := layoutCall(api, "get_gateway_ledger", "{}")
	var wire struct {
		Accounts []struct {
			Name    string `json:"name"`
			Records int    `json:"records"`
			Intents int    `json:"intents"`
		} `json:"accounts"`
		Models []struct {
			Name    string `json:"name"`
			Records int    `json:"records"`
			Intents int    `json:"intents"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Accounts) != 1 || wire.Accounts[0].Records != 1 {
		t.Fatalf("the account breakdown must carry the record count: %+v", wire.Accounts)
	}
	if wire.Accounts[0].Intents != 0 {
		t.Fatalf("the misleading intents key must be gone: %+v", wire.Accounts[0])
	}
	if len(wire.Models) != 1 || wire.Models[0].Records != 1 || wire.Models[0].Intents != 0 {
		t.Fatalf("the model breakdown must carry the record count only: %+v", wire.Models[0])
	}
}

func TestGatewayLedgerCommandPreservesBrokenSettings(t *testing.T) {
	api := fixtureAPI(t, 0)
	path := filepath.Join(api.SettingsDir, "settings.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := layoutCall(api, "get_gateway_ledger", "{}"); got.Code != http.StatusServiceUnavailable {
		t.Fatalf("unreadable settings must be reported: %d %s", got.Code, got.Body)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "{" {
		t.Fatalf("a ledger read moved or rewrote settings: %q, %v", data, err)
	}
}

func TestGatewayLedgerWorkbenchBrowser(t *testing.T) {
	browserCheck := os.Getenv("AGENTISLAND_GO_BROWSER_CHECK")
	if browserCheck == "" {
		t.Skip("run scripts/test-go-desktop.py to include the browser regression")
	}
	root := t.TempDir()
	if _, err := ledger.New(filepath.Join(root, "empty", "ledger")); err != nil {
		t.Fatal(err)
	}
	journal, err := ledger.New(filepath.Join(root, "used", "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for _, intent := range []ledger.Intent{
		{ID: "a1", RequestID: "request-a", Attempt: 1, Upstream: "alpha"},
		{ID: "a2", RequestID: "request-a", Attempt: 2, Upstream: "beta"},
		{ID: "legacy", Upstream: "alpha"},
	} {
		if err := journal.WriteIntent(intent); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: intent.ID, Status: ledger.StatusOK}); err != nil {
			t.Fatal(err)
		}
	}
	api := fixtureAPI(t, 0)
	api.Demo = true
	api.BootRoute = "tokenAnalytics"
	server := httptest.NewServer(Handler(api))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", browserCheck, "test-go-desktop-gateway-ledger.mjs")
	cmd.Env = append(os.Environ(), "AGENTISLAND_GO_DESKTOP_URL="+server.URL,
		"AGENTISLAND_GO_DESKTOP_SETTINGS="+filepath.Join(api.SettingsDir, "settings.json"),
		"AGENTISLAND_GATEWAY_FIXTURE="+root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gateway ledger browser check: %v\n%s", err, out)
	} else {
		t.Logf("%s", out)
	}
}

// TestGatewayLedgerBillsWhenAConfigIsDeclared pins the fee view: with a
// config path the ledger gains a priced bill, and without one it must say so
// rather than show zero spend.
func TestGatewayLedgerBillsWhenAConfigIsDeclared(t *testing.T) {
	dir := t.TempDir()
	journal, err := ledger.New(filepath.Join(dir, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	id := ledger.NewID("bill", "1")
	if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "priced", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, Usage: map[string]int64{"input": 1000000}}); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	body := `schema_version: 1
listen: {host: 127.0.0.1, port: 3425}
upstreams:
  - name: up
    base_url: https://api.example.com/v1
    auth_ref: ENV:K
    models: [priced]
tokens:
  - id: local
    hash: sha256:abc
    allow_models: ["*"]
    group: team
routes:
  - model: priced
    strategy: order
    members: [up]
currency: USD
prices:
  - model: priced
    input_per_m: 1000000
`
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	view := ReadGatewayLedger(dir, cfgPath)
	if !view.BillingConfigured || view.BillingReason != "" {
		t.Fatalf("a loadable config is billing-configured: %+v", view)
	}
	if view.Bill == nil || !view.Bill.Complete || len(view.Bill.Tokens) != 1 || view.Bill.Tokens[0].Micro <= 0 {
		t.Fatalf("the bill must price the recorded usage: %+v", view.Bill)
	}
	countsOnly := ReadGatewayLedger(dir, "")
	if countsOnly.BillingConfigured || countsOnly.Bill != nil {
		t.Fatalf("without a config path there is no price: %+v", countsOnly)
	}
}

// TestGatewayLedgerKeepsAllowancesOutOfTheBill is the reason quotas are a
// sibling of the bill rather than a field inside it. An allowance is compared
// against tokens at admission, so it needs no price: a bill that says
// complete=false because some request was unpriced must not take a limit that
// is still enforced down with it. Both readings are reachable at once — a
// declared route with no declared price, which is unpriced and not free.
func TestGatewayLedgerKeepsAllowancesOutOfTheBill(t *testing.T) {
	dir := t.TempDir()
	journal, err := ledger.New(filepath.Join(dir, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	id := ledger.NewID("quota", "1")
	if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "m", Upstream: "up", GroupID: ledger.NewID("quota-group", "team")}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, Usage: map[string]int64{"input": 40}}); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	// The price table prices a model this route does not use, so every request
	// is unpriced: the bill is incomplete, and the allowances still apply.
	body := `schema_version: 1
listen: {host: 127.0.0.1, port: 3425}
upstreams:
  - name: up
    base_url: https://api.example.com/v1
    auth_ref: ENV:K
    models: [m]
tokens:
  - id: local
    hash: sha256:abc
    allow_models: ["*"]
    group: team
    budget: 100
groups:
  - name: team
    budget: 200
routes:
  - model: m
    strategy: order
    members: [up]
    budget: 300
currency: USD
prices:
  - model: a-model-this-route-does-not-use
    input_per_m: 1
`
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	view := ReadGatewayLedger(dir, cfgPath)
	if view.BillingReason != "" || view.Bill == nil {
		t.Fatalf("this fixture must produce a bill, or the test proves nothing: %+v", view)
	}
	if view.Bill.Complete || view.Bill.Unpriced == 0 {
		t.Fatalf("this fixture must leave the bill incomplete: %+v", view.Bill)
	}
	if len(view.Quotas) != 3 {
		t.Fatalf("the three declared allowances must be reported alongside an incomplete bill: %+v", view.Quotas)
	}
	scopes := map[string]bool{}
	for _, row := range view.Quotas {
		scopes[row.Scope] = true
		if row.Used != 40 {
			t.Fatalf("each declared allowance saw the same single request: %+v", row)
		}
	}
	if !scopes[billing.QuotaToken] || !scopes[billing.QuotaGroup] || !scopes[billing.QuotaRoute] {
		t.Fatalf("all three enforced scopes must be reported: %+v", view.Quotas)
	}
	// Declaring no config declares no allowance: that is "unknown", not "zero".
	countsOnly := ReadGatewayLedger(dir, "")
	if len(countsOnly.Quotas) != 0 {
		t.Fatalf("without a config nobody declared an allowance: %+v", countsOnly.Quotas)
	}
}

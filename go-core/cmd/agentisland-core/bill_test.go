package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
)

type billOutput struct {
	SchemaVersion int   `json:"schema_version"`
	Complete      *bool `json:"complete"`
	Unpriced      *int  `json:"unpriced"`
	Interrupted   *int  `json:"interrupted"`
	Tokens        []struct {
		Token    string           `json:"Token"`
		Group    string           `json:"Group"`
		Requests int              `json:"Requests"`
		Unpriced int              `json:"Unpriced"`
		Micro    int64            `json:"Micro"`
		Usage    map[string]int64 `json:"Usage"`
	} `json:"tokens"`
}

// TestGatewayBillPricesRecordedUsage is the end-to-end shape: a journal on
// disk, a config with prices, and the bill that comes out.
func TestGatewayBillPricesRecordedUsage(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	// Two served requests for one token: one priced, one with no usage record.
	for i, model := range []string{"priced", "unpriced"} {
		id := ledger.NewID("bill", fmt.Sprint(i))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: model, Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		var usage map[string]int64
		if model == "priced" {
			usage = map[string]int64{"input": 1_000_000}
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, Usage: usage}); err != nil {
			t.Fatal(err)
		}
	}
	// An interrupted entry must not be billed at all.
	orphan := ledger.NewID("bill", "orphan")
	if err := journal.WriteIntent(ledger.Intent{ID: orphan, AtMS: 1, Token: "local", Model: "priced", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}

	configPath := filepath.Join(root, "config.yaml")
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
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	captured, code, err := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("bill: code=%d err=%v", code, err)
	}
	var out billOutput
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("bill output is not JSON: %v %s", err, captured)
	}
	if out.SchemaVersion != 1 || len(out.Tokens) != 1 {
		t.Fatalf("one token, one bill: %s", captured)
	}
	bill := out.Tokens[0]
	// Two served requests; the interrupted one is skipped.
	if bill.Requests != 2 {
		t.Fatalf("requests: %+v", bill)
	}
	// The entry with no usage is listed as unpriced, not billed as zero.
	if bill.Unpriced != 1 {
		t.Fatalf("the entry with no usage must be listed as unpriced: %+v", bill)
	}
	// 1M input tokens at 1e6 micro-units per million.
	if bill.Micro != 1_000_000 {
		t.Fatalf("priced total: %+v", bill)
	}
	if out.Complete == nil || *out.Complete || out.Unpriced == nil || *out.Unpriced != 1 || out.Interrupted == nil || *out.Interrupted != 1 {
		t.Fatalf("missing usage and interrupted attempts must be reported separately: %s", captured)
	}
	if bill.Group != "team" {
		t.Fatalf("the token's group must travel with the bill: %+v", bill)
	}
}

// TestGatewayBillExcludesCacheAvoidedUsage is the accounting boundary: a cache
// hit carries the usage it avoided, and that usage must not be billed.
//
// One upstream call of 1M input tokens was made. The second record is the
// answer replayed from cache — the same 1M tokens, spent once. Billing both
// would charge for a call that never happened, which is exactly the "double
// count" the ledger's rule (one fact, one price) forbids.
func TestGatewayBillExcludesCacheAvoidedUsage(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	records := []struct {
		upstream string
	}{{"up"}, {gateway.CacheUpstreamSentinel}}
	for i, record := range records {
		id := ledger.NewID("cache-bill", fmt.Sprint(i))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "priced", Upstream: record.upstream}); err != nil {
			t.Fatal(err)
		}
		usage := map[string]int64{"input": 1_000_000}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, Usage: usage}); err != nil {
			t.Fatal(err)
		}
	}

	configPath := filepath.Join(root, "config.yaml")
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
routes:
  - model: priced
    strategy: order
    members: [up]
currency: USD
prices:
  - model: priced
    input_per_m: 1000000
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	captured, code, err := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("bill: code=%d err=%v", code, err)
	}
	var out billOutput
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("bill output is not JSON: %v %s", err, captured)
	}
	if len(out.Tokens) != 1 {
		t.Fatalf("one token, one bill: %s", captured)
	}
	bill := out.Tokens[0]
	// One record is a real upstream call, one is a replay from cache. The bill
	// answers "what do I owe", so only the real call is a billed request. The
	// cache's own count lives in "gateway cache stats".
	if bill.Requests != 1 {
		t.Fatalf("only a real upstream call is billed: %+v", bill)
	}
	// One call's worth of input tokens, priced once.
	if bill.Micro != 1_000_000 {
		t.Fatalf("the avoided usage must not be billed: %+v", bill)
	}
	if bill.Unpriced != 0 {
		t.Fatalf("nothing here is unpriced: %+v", bill)
	}
	if out.Complete == nil || !*out.Complete || out.Unpriced == nil || *out.Unpriced != 0 || out.Interrupted == nil || *out.Interrupted != 0 {
		t.Fatalf("a priced request plus a cache hit is complete: %s", captured)
	}
}

// TestGatewayBillDeclaresIncompleteTotals pins what a bill must not imply: a
// total that silently omits unpriced requests reads as the whole invoice. The
// document has to say the number is short and by how much.
func TestGatewayBillDeclaresIncompleteTotals(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for i, model := range []string{"priced", "unknown"} {
		id := ledger.NewID("bill-incomplete", fmt.Sprint(i))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: model, Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, Usage: map[string]int64{"input": 1_000_000}}); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(root, "config.yaml")
	body := `schema_version: 1
listen: {host: 127.0.0.1, port: 3425}
upstreams:
  - name: up
    base_url: https://api.example.com/v1
    auth_ref: ENV:K
    models: [priced, unknown]
tokens:
  - id: local
    hash: sha256:abc
    allow_models: ["*"]
routes:
  - model: priced
    strategy: order
    members: [up]
currency: USD
prices:
  - model: priced
    input_per_m: 1000000
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captured, code, err := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("bill: code=%d err=%v", code, err)
	}
	var out struct {
		Complete *bool `json:"complete"`
		Unpriced int   `json:"unpriced"`
		Tokens   []struct {
			Micro int64 `json:"Micro"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("bill output is not JSON: %v %s", err, captured)
	}
	if out.Complete == nil || *out.Complete {
		t.Fatalf("a bill with unpriced requests must declare itself incomplete: %s", captured)
	}
	if out.Unpriced != 1 {
		t.Fatalf("the shortfall must be counted once, in the document: %s", captured)
	}
	if out.Tokens[0].Micro != 1_000_000 {
		t.Fatalf("the priced part stays a real figure: %s", captured)
	}
}

// TestGatewayBillDeclaresInterruptedAttempts pins the other kind of unknown:
// an intent with no result may have consumed tokens upstream. Skipping the
// record silently would let the invoice read as final.
func TestGatewayBillDeclaresInterruptedAttempts(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	id := ledger.NewID("bill-interrupted", "served")
	if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "priced", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, Usage: map[string]int64{"input": 1_000_000}}); err != nil {
		t.Fatal(err)
	}
	cut := ledger.NewID("bill-interrupted", "cut")
	if err := journal.WriteIntent(ledger.Intent{ID: cut, AtMS: 1, Token: "local", Model: "priced", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.yaml")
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
routes:
  - model: priced
    strategy: order
    members: [up]
currency: USD
prices:
  - model: priced
    input_per_m: 1000000
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captured, code, err := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("bill: code=%d err=%v", code, err)
	}
	var out billOutput
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("bill output is not JSON: %v %s", err, captured)
	}
	if out.Interrupted == nil || *out.Interrupted != 1 {
		t.Fatalf("the unfinished attempt must be counted: %s", captured)
	}
	if out.Complete == nil || *out.Complete {
		t.Fatalf("an unfinished attempt makes the total a floor: %s", captured)
	}
	if out.Unpriced == nil || *out.Unpriced != 0 {
		t.Fatalf("an unfinished attempt is not an unpriced one: %s", captured)
	}
}

// TestGatewayBillGroupsByAccount pins the end-to-end path: the account declared
// on the upstream travels through the journal into the bill, so an operator can
// say which account paid for what.
func TestGatewayBillGroupsByAccount(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for i, account := range []string{"team-a", "team-b"} {
		id := ledger.NewID("bill-account", fmt.Sprint(i))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "priced", Upstream: "up", Account: account}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, Usage: map[string]int64{"input": 1_000_000}}); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(root, "config.yaml")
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
routes:
  - model: priced
    strategy: order
    members: [up]
currency: USD
prices:
  - model: priced
    input_per_m: 1000000
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captured, code, err := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("bill: code=%d err=%v", code, err)
	}
	var out struct {
		Accounts []struct {
			Account  string `json:"Account"`
			Requests int    `json:"Requests"`
			Micro    int64  `json:"Micro"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("bill output is not JSON: %v %s", err, captured)
	}
	if len(out.Accounts) != 2 {
		t.Fatalf("two accounts, one each: %s", captured)
	}
	for _, account := range out.Accounts {
		if account.Requests != 1 || account.Micro != 1_000_000 {
			t.Fatalf("each account paid for one request: %s", captured)
		}
		if account.Account != "team-a" && account.Account != "team-b" {
			t.Fatalf("the frozen label must travel: %s", captured)
		}
	}
}

// captureStdout runs fn with stdout redirected to a pipe and returns what it
// wrote, together with the exit code.
//
// The earlier version dropped the output whenever fn failed, which made a
// command's own refusal text unassertable: exactly the part worth testing. A
// refusal is a successful capture of a non-zero exit.
var suffixCounter int

func idSuffix() string {
	suffixCounter++
	return fmt.Sprintf("%d", suffixCounter)
}

// captureStdout runs fn with stdout redirected to a pipe and returns what it
// wrote, together with the exit code. A non-zero exit is a captured result.
func captureStdout(fn func() int) (string, int, error) {
	saved := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		return "", 0, err
	}
	os.Stdout = writer
	code := fn()
	writer.Close()
	os.Stdout = saved
	body, readErr := io.ReadAll(reader)
	reader.Close()
	return string(body), code, readErr
}

// TestGatewayBillUsesPriceHistory pins the end-to-end promise: with two price
// versions in the config, an early request keeps its early price and a later
// request uses the new one. Rewriting the current price must not change the
// old charge.
func TestGatewayBillUsesPriceHistory(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id string
		at int64
	}{
		{"early", 1000},
		{"late", 5000},
	} {
		if err := journal.WriteIntent(ledger.Intent{ID: c.id, AtMS: c.at, Token: "local", Model: "m", Upstream: "up"}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: c.id, Status: ledger.StatusOK, Usage: map[string]int64{"input": 1_000_000}}); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(root, "config.yaml")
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
routes:
  - model: m
    strategy: order
    members: [up]
currency: USD
prices:
  - model: m
    input_per_m: 900
price_history:
  - effective_at_ms: 1000
    prices:
      - model: m
        input_per_m: 100
  - effective_at_ms: 3000
    prices:
      - model: m
        input_per_m: 200
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	captured, code, err := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("bill: code=%d err=%v out=%s", code, err, captured)
	}
	var out billOutput
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("bill output is not JSON: %v %s", err, captured)
	}
	if len(out.Tokens) != 1 {
		t.Fatalf("one token expected: %s", captured)
	}
	// Early request at 100 micro-units + late request at 200 micro-units.
	if out.Tokens[0].Micro != 300 {
		t.Fatalf("history was ignored: micro=%d want 300: %s", out.Tokens[0].Micro, captured)
	}
}

// TestGatewayBillProjectsUsesLedgerValue pins the end-to-end path: a project
// stored in the ledger reaches the bill even though the token is not in the
// config any more. The ledger is the record, not the current config.
func TestGatewayBillProjectsUsesLedgerValue(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"alpha", "alpha", "beta"} {
		id := ledger.NewID("bill", fmt.Sprintf("%s-%s", p, idSuffix()))
		if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "priced", Upstream: "up", Project: p}); err != nil {
			t.Fatal(err)
		}
		if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, Usage: map[string]int64{"input": 1_000_000}}); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(root, "config.yaml")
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
    project: gamma
routes:
  - model: priced
    strategy: order
    members: [up]
currency: USD
prices:
  - model: priced
    input_per_m: 1000000
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Tokens []struct {
			Token string `json:"Token"`
		} `json:"tokens"`
		Projects []struct {
			Project  string `json:"Project"`
			Requests int    `json:"Requests"`
			Micro    int64  `json:"Micro"`
		} `json:"projects"`
	}
	captured, code, err := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("bill: code=%d err=%v out=%s", code, err, captured)
	}
	if err := json.Unmarshal([]byte(captured), &out); err != nil {
		t.Fatalf("bill output is not JSON: %v %s", err, captured)
	}
	if len(out.Projects) != 2 {
		t.Fatalf("alpha and beta expected: %s", captured)
	}
	if out.Projects[0].Project != "alpha" || out.Projects[0].Requests != 2 || out.Projects[0].Micro != 2_000_000 {
		t.Fatalf("alpha: %+v", out.Projects[0])
	}
	if out.Projects[1].Project != "beta" || out.Projects[1].Requests != 1 || out.Projects[1].Micro != 1_000_000 {
		t.Fatalf("beta: %+v", out.Projects[1])
	}
}

// A bill without a unit is a number nobody can act on. The currency is
// validated at load and echoed in the bill; an undeclared one is named as
// undeclared rather than filled in with a likely guess.
func TestGatewayBillDeclaresItsCurrency(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	journal, err := ledger.New(filepath.Join(state, "ledger"))
	if err != nil {
		t.Fatal(err)
	}
	id := ledger.NewID("bill", "currency")
	if err := journal.WriteIntent(ledger.Intent{ID: id, AtMS: 1, Token: "local", Model: "priced", Upstream: "up"}); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, Usage: map[string]int64{"input": 1_000_000}}); err != nil {
		t.Fatal(err)
	}
	base := `schema_version: 1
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
routes:
  - model: priced
    strategy: order
    members: [up]
`
	configPath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(configPath, []byte(base+"currency: CNY\nprices:\n  - model: priced\n    input_per_m: 4000000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	captured, code, err := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if err != nil || code != 0 {
		t.Fatalf("bill: code=%d err=%v out=%s", code, err, captured)
	}
	var out struct {
		Currency  string `json:"currency"`
		MicroUnit string `json:"micro_unit"`
	}
	if json.Unmarshal([]byte(captured), &out) != nil {
		t.Fatalf("bill output is not JSON: %s", captured)
	}
	if out.Currency != "CNY" || !strings.Contains(out.MicroUnit, "CNY") {
		t.Fatalf("the bill must name its currency and unit: %s", captured)
	}
}

// A price table without a currency is refused: the amounts are micro-units
// of something, and a bill cannot say what.
func TestGatewayBillRefusesPricesWithoutCurrency(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.yaml")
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
routes:
  - model: m
    strategy: order
    members: [up]
prices:
  - model: m
    input_per_m: 100
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state")
	_, code, _ := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if code != 2 {
		t.Fatalf("prices without a currency must be refused at load, got %d", code)
	}
}

// A currency without a price table prices nothing; declaring one would
// look like billing is configured when it is not.
func TestGatewayBillRefusesCurrencyWithoutPrices(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.yaml")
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
routes:
  - model: m
    strategy: order
    members: [up]
currency: USD
`
	if err := os.WriteFile(configPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state")
	_, code, _ := captureStdout(func() int {
		return runGatewayBill([]string{"--config", configPath, "--state-dir", state})
	})
	if code != 2 {
		t.Fatalf("a currency without prices must be refused at load, got %d", code)
	}
}

package billing

import (
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

func pricedConfig(t *testing.T) config.Config {
	t.Helper()
	c := config.Default()
	c.Currency = "USD"
	c.Listen = config.Listen{Host: "127.0.0.1", Port: 1}
	c.Prices = nil
	return c
}

func TestBuildBillDocumentCountsInterruptedSeparately(t *testing.T) {
	cfg := pricedConfig(t)
	entries := []ledger.Entry{
		{ID: "a", Status: ledger.StatusOK, Token: "local", Model: "m", Usage: nil},
		{ID: "b", Status: ledger.StatusInterrupted, Token: "local", Model: "m"},
	}
	doc, err := BuildBillDocument(&cfg, entries)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Interrupted != 1 {
		t.Fatalf("interrupted must be a separate count: %+v", doc)
	}
	if doc.Complete {
		t.Fatalf("a missing usage record is not complete: %+v", doc)
	}
}

func TestBuildBillDocumentSkipsCacheHits(t *testing.T) {
	cfg := pricedConfig(t)
	entries := []ledger.Entry{
		{ID: "a", Status: ledger.StatusOK, Token: "local", Model: "m", Upstream: gateway.CacheUpstreamSentinel},
	}
	doc, _ := BuildBillDocument(&cfg, entries)
	if len(doc.Tokens) != 0 {
		t.Fatalf("a cache hit spends nothing: %+v", doc.Tokens)
	}
}

func TestBuildBillDocumentGroupsByFrozenAccountAndProject(t *testing.T) {
	cfg := pricedConfig(t)
	cfg.Currency = "USD"
	cfg.Prices = []gateway.Price{{Model: "m", InputPerM: 1000000}}
	entries := []ledger.Entry{
		{ID: "a", Status: ledger.StatusOK, Token: "local", Model: "m", Account: "team-a", Project: "p1", Usage: map[string]int64{"input": 1000000}},
		{ID: "b", Status: ledger.StatusOK, Token: "local", Model: "m", Usage: map[string]int64{"input": 1000000}},
	}
	doc, err := BuildBillDocument(&cfg, entries)
	if err != nil {
		t.Fatal(err)
	}
	find := func(rows []BillGroupRow, name string) BillGroupRow {
		for _, r := range rows {
			if r.Name == name {
				return r
			}
		}
		t.Fatalf("missing group %q in %+v", name, rows)
		return BillGroupRow{}
	}
	if got := find(doc.Accounts, "team-a"); got.Micro <= 0 || got.Requests != 1 {
		t.Fatalf("account group: %+v", got)
	}
	if got := find(doc.Accounts, gateway.UnassignedAccount); got.Requests != 1 {
		t.Fatalf("unlabelled account must stay visible: %+v", got)
	}
	if got := find(doc.Projects, "p1"); got.Requests != 1 {
		t.Fatalf("project group: %+v", got)
	}
	if got := find(doc.Projects, gateway.UnassignedProject); got.Requests != 1 {
		t.Fatalf("unlabelled project must stay visible: %+v", got)
	}
}

func TestBuildBillDocumentGroupsByRouteModel(t *testing.T) {
	cfg := pricedConfig(t)
	cfg.Currency = "USD"
	cfg.Prices = []gateway.Price{{Model: "m", InputPerM: 1000000}}
	entries := []ledger.Entry{
		{ID: "a", Status: ledger.StatusOK, Token: "local", Model: "m", Usage: map[string]int64{"input": 1000000}},
		{ID: "b", Status: ledger.StatusOK, Token: "local", Model: "other", Usage: map[string]int64{"input": 500000}},
	}
	doc, err := BuildBillDocument(&cfg, entries)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Models) != 2 {
		t.Fatalf("two route models, got %+v", doc.Models)
	}
	for _, row := range doc.Models {
		if row.Name != "m" && row.Name != "other" {
			t.Fatalf("grouped on the route name: %+v", row)
		}
	}
}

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

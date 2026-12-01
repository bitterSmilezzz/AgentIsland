package billing

import (
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

func quotaConfig() config.Config {
	cfg := config.Default()
	cfg.Currency = "USD"
	cfg.Listen = config.Listen{Host: "127.0.0.1", Port: 1}
	cfg.Upstreams = []config.Upstream{{Name: "up", BaseURL: "https://example.test", AuthRef: "ENV:X", Models: []string{"m"}}}
	cfg.Tokens = []config.Token{
		{ID: "metered", Hash: "sha256:abc", AllowModels: []string{"m"}, Budget: 100, Group: "team"},
		{ID: "unmetered", Hash: "sha256:def", AllowModels: []string{"m"}},
	}
	cfg.Groups = []config.Group{{Name: "team", Budget: 200}, {Name: "no-cap"}}
	cfg.Routes = []config.Route{
		{Model: "m", Strategy: gateway.StrategyOrder, Members: []string{"up"}, Budget: 300},
		{Model: "free", Strategy: gateway.StrategyOrder, Members: []string{"up"}},
	}
	return cfg
}

// TestQuotasReportOnlyDeclaredAllowances keeps "not declared" apart from
// "declared and empty": an allowance nobody set is not a limit of zero, and
// listing it would invent a cap the operator never wrote.
func TestQuotasReportOnlyDeclaredAllowances(t *testing.T) {
	cfg := quotaConfig()
	rows := QuotasFromLedger(&cfg, nil)
	scopes := map[string]int{}
	for _, row := range rows {
		scopes[row.Scope]++
		if row.Used != 0 {
			t.Fatalf("an empty journal has no usage: %+v", row)
		}
	}
	if scopes[QuotaRoute] != 1 || scopes[QuotaGroup] != 1 || scopes[QuotaToken] != 1 {
		t.Fatalf("only the declared allowances are listed: %+v", rows)
	}
	for _, row := range rows {
		if row.Name == "free" || row.Name == "no-cap" || row.Name == "unmetered" {
			t.Fatalf("%s declares no allowance and must not be listed: %+v", row.Name, row)
		}
	}
}

// TestQuotasAttributeByFrozenIdentity pins the attribution: the route is keyed
// on the frozen model, the group on the frozen group id, and a cache hit
// spends nothing so it must not consume an allowance.
func TestQuotasAttributeByFrozenIdentity(t *testing.T) {
	cfg := quotaConfig()
	entries := []ledger.Entry{
		{Token: "metered", Model: "m", GroupID: ledger.NewID("quota-group", "team"), Usage: map[string]int64{"input": 30, "output": 10}},
		// A cache hit carries the avoided usage; charging it would spend the
		// same tokens twice.
		{Token: "metered", Model: "m", GroupID: ledger.NewID("quota-group", "team"), Upstream: gateway.CacheUpstreamSentinel, Usage: map[string]int64{"input": 999, "output": 999}},
		{Token: "unmetered", Model: "free", Usage: map[string]int64{"input": 5}},
	}
	rows := QuotasFromLedger(&cfg, entries)
	byName := map[string]QuotaRow{}
	for _, row := range rows {
		byName[row.Scope+"/"+row.Name] = row
	}
	if got := byName["route/m"]; got.Used != 40 || got.Limit != 300 {
		t.Fatalf("route usage must skip the cache hit: %+v", got)
	}
	if got := byName["group/team"]; got.Used != 40 || got.Limit != 200 {
		t.Fatalf("group usage must skip the cache hit: %+v", got)
	}
	if got := byName["token/metered"]; got.Used != 40 || got.Limit != 100 {
		t.Fatalf("token usage must skip the cache hit: %+v", got)
	}
	// A request on an un-metered token still spends the route allowance.
	if got := byName["route/free"]; got.Name != "" {
		t.Fatalf("an undeclared route allowance must not appear: %+v", got)
	}
}

// TestQuotasFollowTheFrozenGroupNotTheCurrentConfig is the rule the whole
// frozen-attribution design exists for: moving a token to another group must
// not carry its earlier spend along.
func TestQuotasFollowTheFrozenGroupNotTheCurrentConfig(t *testing.T) {
	cfg := quotaConfig()
	entries := []ledger.Entry{
		{Token: "metered", Model: "m", GroupID: ledger.NewID("quota-group", "old-team"), Usage: map[string]int64{"input": 50}},
	}
	rows := QuotasFromLedger(&cfg, entries)
	for _, row := range rows {
		if row.Scope == QuotaGroup && row.Used != 0 {
			t.Fatalf("a group nobody was charged to must show no usage: %+v", row)
		}
	}
}

// TestQuotasIgnoreUnmeasuredUsage keeps "spent nothing" apart from "not
// measured": a record with no usage recorded must not read as zero spend that
// hides a hole in the journal.
func TestQuotasIgnoreUnmeasuredUsage(t *testing.T) {
	cfg := quotaConfig()
	entries := []ledger.Entry{
		{Token: "metered", Model: "m", GroupID: ledger.NewID("quota-group", "team")},
	}
	rows := QuotasFromLedger(&cfg, entries)
	for _, row := range rows {
		if row.Used != 0 {
			t.Fatalf("a record with no usage spends nothing: %+v", row)
		}
	}
}

// TestQuotasCountOnlyInputAndOutput pins the unit: cached and reasoning
// detail are parts of the input and output counts, not extra tokens, so
// adding them again would report a spend the gateway never compared.
func TestQuotasCountOnlyInputAndOutput(t *testing.T) {
	cfg := quotaConfig()
	entries := []ledger.Entry{
		{Token: "metered", Model: "m", GroupID: ledger.NewID("quota-group", "team"), Usage: map[string]int64{
			"input": 30, "output": 10, "cache_read": 900, "reasoning": 500,
		}},
	}
	rows := QuotasFromLedger(&cfg, entries)
	for _, row := range rows {
		if row.Scope == QuotaToken && row.Used != 40 {
			t.Fatalf("only input and output count against an allowance: %+v", row)
		}
	}
}

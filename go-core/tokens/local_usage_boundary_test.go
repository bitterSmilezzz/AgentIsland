package tokens

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestLocalUsageDoesNotCountGatewayLedger is the "本机与网关不双计" boundary.
//
// The gateway journal records what its own upstream calls cost; the local
// collector records what an agent's session files say. Both can describe the
// same request when traffic is proxied, so the local collector must never read
// the journal: doing so would count one request twice under two names.
//
// The check is structural rather than numeric: a journal file placed where the
// collector scans is not a session dialect it understands, so it contributes
// nothing. If someone later adds the journal as a usage source, this test is
// what fails first.
func TestLocalUsageDoesNotCountGatewayLedger(t *testing.T) {
	root := t.TempDir()
	ledger := filepath.Join(root, "ledger")
	if err := os.MkdirAll(ledger, 0o700); err != nil {
		t.Fatal(err)
	}
	// A record shaped exactly like a real journal line, with usage the collector
	// would happily add if it treated it as a session file.
	// One line carries both the journal's upstream field and its usage, which is
	// what a reader that treats the journal as a usage source would key on.
	record := `{"v":1,"id":"gateway-1","at_ms":1,"token":"local","model":"m","upstream":"up","status":"ok","duration_ms":10,"usage":{"input":1000000,"output":200000}}
`
	if err := os.WriteFile(filepath.Join(ledger, "ledger-000001.jsonl"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	report := BuildAgentReport(AgentSource{ID: "codex", Name: "Codex", Roots: []string{root}}, time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC))
	if report.Usage.Tokens24h != 0 || report.Usage.TokensTotal != 0 {
		t.Fatalf("gateway journal must not be read as local usage: %+v", report.Usage)
	}
	if len(report.Models24h) != 0 || len(report.ModelsTotal) != 0 {
		t.Fatalf("gateway models must not appear in the local report: %+v %+v", report.Models24h, report.ModelsTotal)
	}
}

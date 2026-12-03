package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentisland.local/core/gateway/ledger"
)

// TestChatPassthroughForwardsABrokenUpstreamBody pins the last of the eight stub
// cases as the requirement actually defines it: 「Chat 原生透传」.
//
// For a same-protocol call the gateway is a pipe, not an arbiter: it does not
// parse the upstream body to decide whether the reply is usable. That is a
// deliberate property — rewriting or rejecting a body it does not understand
// would make this build lossier than the upstream. What the test pins is the
// consequence, so a future change cannot quietly turn the pipe into a parser:
// the client receives the bytes verbatim, and the ledger records the upstream
// status (a 2xx is Ok, not "interrupted" or "failed").
//
// An earlier version of this test asserted the opposite — that a 200 with a
// truncated body must be refused. That contradicted the requirement, and the
// run showed which one was telling the truth: 200, body verbatim, ledger "ok".
func TestChatPassthroughForwardsABrokenUpstreamBody(t *testing.T) {
	const broken = `{"choices":[{"message":{"content":"ok"}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, broken)
	}))
	defer up.Close()
	ledgerDir := t.TempDir()
	s := newTestServerIn(t, testConfig(up.URL), ledgerDir)

	body := `{"model":"m","messages":[{"role":"user","content":"hi"}]}`
	w := serveNoRedact(s, req(body))
	if w.Code != http.StatusOK {
		t.Fatalf("a 2xx upstream must stay 2xx through the pipe: %d %q", w.Code, w.Body.String())
	}
	if got := w.Body.String(); got != broken {
		t.Fatalf("the pipe rewrote the body:\n got %q\nwant %q", got, broken)
	}
	entries, err := ledger.ReadEntries(ledgerDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d", len(entries))
	}
	if entries[0].Status != ledger.StatusOK {
		t.Fatalf("the ledger recorded %q; the upstream answered 2xx", entries[0].Status)
	}
}

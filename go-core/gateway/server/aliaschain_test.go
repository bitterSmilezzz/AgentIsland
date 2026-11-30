package server

import (
	"net/http"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
)

// TestAliasChainReachesTheUpstream pins the whole chain on the real request
// path, which is not the same fact as the resolver resolving it.
//
// A three-hop chain has three ways to be wrong while the resolver unit test
// stays green: the server could route on the resolved model but forward the
// client's name, record the requested name in the ledger, or rewrite only the
// first hop. Each of those sends an upstream a model it never declared.
func TestAliasChainReachesTheUpstream(t *testing.T) {
	up, seen := upstreamRecorder(t)
	cfg := testConfig(up.URL)
	// a -> b -> c -> m, where m is the model the upstream actually declares.
	cfg.Tokens[0].AllowModels = []string{"a", "b", "c", "m"}
	cfg.Routing.Aliases = []gateway.Alias{
		{Name: "a", Model: "b"},
		{Name: "b", Model: "c"},
		{Name: "c", Model: "m"},
	}
	s := newTestServer(t, cfg)
	w := ask(t, s, `{"model":"a","messages":[{"role":"user","content":"hi"}],"max_tokens":8}`)
	if w.Code != http.StatusOK {
		t.Fatalf("the chain must resolve: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 {
		t.Fatalf("exactly one upstream request: %d", len(*seen))
	}
	forwarded := (*seen)[0]
	if !strings.Contains(forwarded, `"model":"m"`) {
		t.Fatalf("the upstream must receive the end of the chain: %s", forwarded)
	}
	// No intermediate name may travel: an upstream that declares only "m"
	// would reject "a", "b" or "c" — and a name that appears only as a
	// substring of another field would make this assertion pass by accident,
	// so the exact quoted form is what is checked.
	for _, intermediate := range []string{`"model":"a"`, `"model":"b"`, `"model":"c"`} {
		if strings.Contains(forwarded, intermediate) {
			t.Fatalf("%s must not reach the upstream: %s", intermediate, forwarded)
		}
	}
	entries := reconcile(t, s)
	if len(entries) != 1 {
		t.Fatalf("exactly one record: %+v", entries)
	}
	// The ledger records the model that was used, not the name the client
	// typed: a bill attributed to an alias would not match the upstream's own
	// invoice.
	if entries[0].Model != "m" {
		t.Fatalf("the ledger must record the end of the chain: %q", entries[0].Model)
	}
	if entries[0].Requested != "a" {
		t.Fatalf("the requested name is kept separately: %q", entries[0].Requested)
	}
}

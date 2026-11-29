package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// routingConfig builds a config with two routes plus the given routing block, so
// a test can state what the operator declared and then assert what the request
// actually reaches.
func routingConfig(upstreamURL string, routing config.RoutingRules) config.Config {
	c := testConfig(upstreamURL)
	// The token must be allowed to use the models these routes declare; the
	// fixture's default allow-list names only "m".
	for i := range c.Tokens {
		c.Tokens[i].AllowModels = []string{"*"}
	}
	c.Routes = []config.Route{
		{Model: "plain", Strategy: gateway.StrategyOrder, Members: []string{"up"}},
		{Model: "vision", Strategy: gateway.StrategyOrder, Members: []string{"up"}},
	}
	c.Routing = routing
	return c
}

// upstreamRecorder answers with the model the request actually carried, so the
// assertion is about what the upstream saw, not about what the client sent.
func upstreamRecorder(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	seen := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := string(ReadAll(r.Body))
		*seen = append(*seen, body)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

// TestAliasResolvesAndRewritesTheModel is the alias contract: the client asks
// for a name the upstream never declared, and the upstream receives the model
// the route declares.
func TestAliasResolvesAndRewritesTheModel(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, routingConfig(up.URL, config.RoutingRules{
		Aliases: []gateway.Alias{{Name: "fast", Model: "plain"}},
	}))
	body := `{"model":"fast","messages":[{"role":"user","content":"hi"}],"max_tokens":8}`
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("X-AgentIsland-No-Redact", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("alias request: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 || !strings.Contains((*seen)[0], `"model":"plain"`) {
		t.Fatalf("the upstream must receive the declared model: %v", *seen)
	}
	if strings.Contains((*seen)[0], `"model":"fast"`) {
		t.Fatalf("the alias must not travel: %v", *seen)
	}
	entries := reconcile(t, s)
	if len(entries) != 1 || entries[0].Model != "plain" {
		t.Fatalf("the ledger records the model that ran: %+v", entries)
	}
	// The trail has to say both what was asked for and how it was resolved,
	// otherwise an alias is invisible after the fact.
	if entries[0].Requested != "fast" || entries[0].Routing != "alias:fast" {
		t.Fatalf("routing trail: requested=%q routing=%q", entries[0].Requested, entries[0].Routing)
	}
}

// TestConditionRulePicksTheTarget pins rule routing on a fact the surface can
// really read: a request carrying an image goes to the vision route.
func TestConditionRulePicksTheTarget(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, routingConfig(up.URL, config.RoutingRules{
		Rules: []gateway.Rule{{
			Name:       "image",
			Conditions: []gateway.Condition{{Kind: gateway.ConditionHasImage, Expected: true}},
			Target:     "vision",
		}},
	}))
	imageBody := `{"model":"plain","max_tokens":8,"messages":[{"role":"user","content":[{"type":"text","text":"what"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`
	textBody := `{"model":"plain","max_tokens":8,"messages":[{"role":"user","content":"just text"}]}`
	ask := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+testToken)
		r.Header.Set("X-AgentIsland-No-Redact", "1")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if w := ask(imageBody); w.Code != http.StatusOK {
		t.Fatalf("image request: %d %q", w.Code, w.Body.String())
	}
	if w := ask(textBody); w.Code != http.StatusOK {
		t.Fatalf("text request: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 2 {
		t.Fatalf("both requests must reach the upstream: %d", len(*seen))
	}
	if !strings.Contains((*seen)[0], `"model":"vision"`) {
		t.Fatalf("a rule must rewrite the model it targets: %v", (*seen)[0])
	}
	if !strings.Contains((*seen)[1], `"model":"plain"`) {
		t.Fatalf("a request that matches nothing keeps its model: %v", (*seen)[1])
	}
	entries := reconcile(t, s)
	if len(entries) != 2 || entries[0].Model != "vision" || entries[1].Model != "plain" {
		t.Fatalf("the ledger must record what ran: %+v", entries)
	}
}

// TestUnroutedModelIsRefused pins the refusal: a name nothing resolves is a
// 403, and no request is spent finding that out.
func TestUnroutedModelIsRefused(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, routingConfig(up.URL, config.RoutingRules{
		Aliases: []gateway.Alias{{Name: "fast", Model: "plain"}},
	}))
	body := `{"model":"nope","messages":[{"role":"user","content":"hi"}],"max_tokens":8}`
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("an undeclared name must be refused: %d", w.Code)
	}
	if len(*seen) != 0 {
		t.Fatalf("no request may be spent on an undeclared name: %d", len(*seen))
	}
	if entries := reconcile(t, s); len(entries) != 0 {
		t.Fatalf("a refused request writes no ledger entry: %+v", entries)
	}
}

// TestNoRoutingKeepsBytesExact pins that a config with no routing block is
// untouched: the request reaches the upstream byte for byte, as before.
func TestNoRoutingKeepsBytesExact(t *testing.T) {
	up, seen := upstreamRecorder(t)
	s := newTestServer(t, routingConfig(up.URL, config.RoutingRules{}))
	body := `{"model":"plain","stream":false,"custom_field":{"keep":"me"},"max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("X-AgentIsland-No-Redact", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("plain request: %d %q", w.Code, w.Body.String())
	}
	if len(*seen) != 1 || (*seen)[0] != body {
		t.Fatalf("a config without routing must not rewrite the body: got %v want %s", *seen, body)
	}
}

var _ = ledger.StatusOK

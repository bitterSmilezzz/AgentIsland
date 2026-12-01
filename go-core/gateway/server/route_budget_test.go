package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
)

func TestRouteBudgetUsesResolvedModelAcrossTokensAndEndpoints(t *testing.T) {
	up := newProbe(t, "up", 4, 2)
	cfg := groupConfig(up.srv.URL, []config.Group{{Name: "team", Budget: 8}},
		config.Token{ID: "quota-first", AllowModels: []string{"*"}},
		config.Token{ID: "quota-second", AllowModels: []string{"*"}, Budget: 8, Group: "team"})
	cfg.Routes[0].Budget = 6
	cfg.Upstreams[0].Models = append(cfg.Upstreams[0].Models, "other")
	cfg.Routes = append(cfg.Routes, config.Route{Model: "other", Strategy: gateway.StrategyOrder, Members: []string{"up"}})
	cfg.Routing.Aliases = []gateway.Alias{{Name: "trial", Model: "m"}}
	s := newTestServer(t, cfg)
	request := func(path, body, bearer string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+bearer)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	if w := request("/v1/chat/completions", strings.Replace(chatAsk, `"m"`, `"trial"`, 1), "quota-first"); w.Code != http.StatusOK {
		t.Fatalf("alias request: %d %s", w.Code, w.Body)
	}
	for _, example := range []struct{ path, body string }{
		{"/v1/chat/completions", chatAsk},
		{"/v1/embeddings", `{"model":"m","input":"fixture"}`},
	} {
		w := request(example.path, example.body, "quota-second")
		if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), gateway.RouteBudgetExceeded) {
			t.Fatalf("%s should share the exhausted route allowance: %d %s", example.path, w.Code, w.Body)
		}
	}
	if up.count() != 1 {
		t.Fatalf("refused requests reached upstream: %d", up.count())
	}
	entries := reconcile(t, s)
	if len(entries) != 1 || entries[0].Model != "m" {
		t.Fatalf("expected one canonical route record: %+v", entries)
	}
	if w := request("/v1/chat/completions", strings.Replace(chatAsk, `"m"`, `"other"`, 1), "quota-second"); w.Code != http.StatusOK {
		t.Fatalf("another route should retain its own allowance: %d %s", w.Code, w.Body)
	}
}

func TestRouteBudgetReservesAcrossTokens(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		entered <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":2}}`)
	}))
	defer up.Close()
	cfg := groupConfig(up.URL, nil, config.Token{ID: "quota-first"}, config.Token{ID: "quota-second"})
	cfg.Routes[0].Budget = 8
	s := newTestServer(t, cfg)
	first := make(chan int, 1)
	go func() { first <- askAs(t, s, "quota-first").Code }()
	select {
	case <-entered:
	case code := <-first:
		t.Fatalf("first request failed before reaching the upstream: %d", code)
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not reach the upstream")
	}
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- askAs(t, s, "quota-second") }()
	select {
	case <-entered:
		t.Fatal("second token reached upstream while the route allowance was reserved")
	case w := <-second:
		if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), gateway.RouteBudgetExceeded) {
			t.Fatalf("expected route refusal: %d %s", w.Code, w.Body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second request did not resolve")
	}
	// The upstream handler is still parked on release: it has to be let go
	// before the test ends, or the server close waits for a request that never
	// finishes and the temporary directory cannot be removed.
	close(release)
	if code := <-first; code != http.StatusOK {
		t.Fatalf("the first request must be served: %d", code)
	}
}

func TestRouteBudgetReloadCountsRecordedUsage(t *testing.T) {
	up := newProbe(t, "up", 4, 2)
	cfg := testConfig(up.srv.URL)
	s := newTestServer(t, cfg)
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("uncapped request: %d %s", w.Code, w.Body)
	}
	next := cfg
	next.Routes = append([]config.Route(nil), cfg.Routes...)
	next.Routes[0].Budget = 6
	expected := config.Diff{Path: "routes[0].budget", Before: "0", After: "6"}
	if preview := config.Preview(cfg, next); len(preview) != 1 || preview[0] != expected {
		t.Fatalf("budget change missing from the preview: %+v", preview)
	}
	if config.Revision(cfg) == config.Revision(next) {
		t.Fatal("route budget change must change the config revision")
	}
	if err := s.ApplyConfig(next); err != nil {
		t.Fatal(err)
	}
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), gateway.RouteBudgetExceeded) {
		t.Fatalf("new allowance should include existing usage: %d %s", w.Code, w.Body)
	}
}

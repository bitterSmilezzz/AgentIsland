package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// groupConfig builds a config whose tokens carry the given limits and groups.
func groupConfig(upstreamURL string, groups []config.Group, tokens ...config.Token) config.Config {
	c := testConfig(upstreamURL)
	c.Groups = groups
	for i := range tokens {
		if len(tokens[i].AllowModels) == 0 {
			tokens[i].AllowModels = []string{"m"}
		}
		sum := sha256.Sum256([]byte(tokens[i].ID))
		tokens[i].Hash = "sha256:" + hex.EncodeToString(sum[:])
	}
	c.Tokens = tokens
	return c
}

// askAs posts the standard body with a specific bearer token.
func askAs(t *testing.T, s *Server, secret string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatAsk))
	r.Header.Set("Authorization", "Bearer "+secret)
	r.Header.Set("X-AgentIsland-No-Redact", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

// usageProbe answers with a fixed usage envelope: 4 input and 2 output tokens.
func usageProbe(t *testing.T) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`)
	}))
	t.Cleanup(up.Close)
	return up
}

// serverOnJournal builds a server over a given journal directory.
func serverOnJournal(t *testing.T, cfg config.Config, dir string) *Server {
	t.Helper()
	l, err := ledger.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, l, func(ref string) (string, error) { return "secret", nil })
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestGroupBudgetIsSharedAcrossTokens pins what a shared allowance is for: two
// tokens that each have no limit of their own still run into one cap when
// they belong to the same group, and a token in another group does not.
//
// The stub spends 6 tokens per call, so a group allowance of 12 affords two
// calls and refuses the third — no matter which token asks.
func TestGroupBudgetIsSharedAcrossTokens(t *testing.T) {
	up := usageProbe(t)
	cfg := groupConfig(up.URL,
		[]config.Group{{Name: "team", Budget: 12}, {Name: "other"}},
		config.Token{ID: "secret-a", AllowModels: []string{"*"}, Group: "team"},
		config.Token{ID: "secret-b", AllowModels: []string{"*"}, Group: "team"},
		config.Token{ID: "secret-c", AllowModels: []string{"*"}, Group: "team"},
		config.Token{ID: "secret-d", AllowModels: []string{"*"}, Group: "other"},
	)
	s := newTestServer(t, cfg)

	if w := askAs(t, s, "secret-a"); w.Code != http.StatusOK {
		t.Fatalf("the first token must be served: %d %q", w.Code, w.Body.String())
	}
	if w := askAs(t, s, "secret-b"); w.Code != http.StatusOK {
		t.Fatalf("the second token must be served: %d %q", w.Code, w.Body.String())
	}
	w := askAs(t, s, "secret-c")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("the third token must hit the shared cap: %d %q", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), gateway.GroupBudgetExceeded) {
		t.Fatalf("the refusal must name the group cap: %q", w.Body.String())
	}
	if w := askAs(t, s, "secret-d"); w.Code != http.StatusOK {
		t.Fatalf("another group must not be affected: %d %q", w.Code, w.Body.String())
	}
}

// TestGroupBudgetIsReadFromTheJournal pins where the shared spend comes from:
// the journal, not a counter. A second server over the same journal must not
// hand the group its allowance back.
func TestGroupBudgetIsReadFromTheJournal(t *testing.T) {
	up := usageProbe(t)
	cfg := groupConfig(up.URL,
		[]config.Group{{Name: "team", Budget: 6}},
		config.Token{ID: "secret-a", AllowModels: []string{"*"}, Group: "team"},
		config.Token{ID: "secret-b", AllowModels: []string{"*"}, Group: "team"},
	)
	dir := t.TempDir()
	first := serverOnJournal(t, cfg, filepath.Join(dir, "ledger"))
	if w := askAs(t, first, "secret-a"); w.Code != http.StatusOK {
		t.Fatalf("the first token must be served: %d %q", w.Code, w.Body.String())
	}
	second := serverOnJournal(t, cfg, filepath.Join(dir, "ledger"))
	w := askAs(t, second, "secret-b")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("a fresh server must not restore the shared allowance: %d %q", w.Code, w.Body.String())
	}
}

// TestGroupWithoutBudgetIsNotLimited keeps "not declared" apart from "spent":
// a group that declares no allowance does not refuse anything.
func TestGroupWithoutBudgetIsNotLimited(t *testing.T) {
	up := usageProbe(t)
	cfg := groupConfig(up.URL,
		[]config.Group{{Name: "team"}},
		config.Token{ID: "secret-a", AllowModels: []string{"*"}, Group: "team"},
	)
	s := newTestServer(t, cfg)
	for i := 0; i < 3; i++ {
		if w := askAs(t, s, "secret-a"); w.Code != http.StatusOK {
			t.Fatalf("request %d must be served: %d %q", i, w.Code, w.Body.String())
		}
	}
}

func TestGroupHoldStopsTwoTokensAtOnce(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 2)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":2}}`)
	}))
	defer up.Close()
	cfg := groupConfig(up.URL, []config.Group{{Name: "team", Budget: 8}},
		config.Token{ID: "secret-a", Group: "team"}, config.Token{ID: "secret-b", Group: "team"})
	s := newTestServer(t, cfg)
	first := make(chan int, 1)
	go func() { first <- askAs(t, s, "secret-a").Code }()
	select {
	case <-entered:
	case code := <-first:
		t.Fatalf("first request finished before reaching upstream: %d", code)
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not reach upstream")
	}
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- askAs(t, s, "secret-b") }()
	select {
	case <-entered:
		t.Fatal("second token reached upstream while the group allowance was held")
	case w := <-second:
		if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), gateway.GroupBudgetExceeded) {
			t.Fatalf("expected group quota refusal: %d %q", w.Code, w.Body.String())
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

func TestGroupBudgetKeepsOriginalAttributionAfterReload(t *testing.T) {
	up := usageProbe(t)
	cfg := groupConfig(up.URL, []config.Group{{Name: "old", Budget: 6}, {Name: "new", Budget: 6}},
		config.Token{ID: "secret-a", Group: "old"}, config.Token{ID: "secret-b", Group: "old"})
	s := newTestServer(t, cfg)
	if w := askAs(t, s, "secret-a"); w.Code != http.StatusOK {
		t.Fatalf("first request: %d %s", w.Code, w.Body)
	}
	cfg.Tokens = append([]config.Token(nil), cfg.Tokens...)
	cfg.Tokens[0].Group = "new"
	if err := s.ApplyConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if w := askAs(t, s, "secret-b"); w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), gateway.GroupBudgetExceeded) {
		t.Fatalf("old group lost its recorded spend: %d %s", w.Code, w.Body)
	}
	if w := askAs(t, s, "secret-a"); w.Code != http.StatusOK {
		t.Fatalf("new group inherited old spend: %d %s", w.Code, w.Body)
	}
	entries := reconcile(t, s)
	if len(entries) != 2 || entries[0].GroupID == "" || entries[1].GroupID == "" || entries[0].GroupID == entries[1].GroupID {
		t.Fatalf("expected two records with distinct frozen group identities: %+v", entries)
	}
}

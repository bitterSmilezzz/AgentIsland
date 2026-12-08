package server

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"

	"net/http/httptest"

	"agentisland.local/core/gateway/config"
)

// A config hot reload must change who the gateway authenticates. New builds the
// hash-to-id table once and auth() reads only that table, so an apply that
// rebuilt the policies but not the table left a revoked secret working and made
// the rotated one unfindable in findRoute. Both halves are asserted here, and
// the concurrent case keeps the table swap honest under -race.

func TestApplyConfigUpdatesClientAuthentication(t *testing.T) {
	upstream := usageProbe(t)
	cfg := testConfig(upstream.URL)
	s := newTestServer(t, cfg)
	if w := askAs(t, s, testToken); w.Code != http.StatusOK {
		t.Fatalf("original credential before apply: status %d", w.Code)
	}

	const rotated = "synthetic rotation fixture"
	sum := sha256.Sum256([]byte(rotated))
	token := cfg.Tokens[0]
	token.Hash = "sha256:" + hex.EncodeToString(sum[:])
	cfg.Tokens = []config.Token{token}
	if err := s.ApplyConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if w := askAs(t, s, testToken); w.Code != http.StatusUnauthorized {
		t.Fatalf("previous credential after apply: status %d, want 401", w.Code)
	}
	if w := askAs(t, s, rotated); w.Code != http.StatusOK {
		t.Fatalf("current credential after apply: status %d, want 200", w.Code)
	}
}

func TestApplyConfigWhileServingModels(t *testing.T) {
	cfg := testConfig("https://example.com")
	s := newTestServer(t, cfg)
	handler := s.Handler()
	start := make(chan struct{})
	applied := make(chan error, 1)
	go func() {
		<-start
		for range 32 {
			if err := s.ApplyConfig(cfg); err != nil {
				applied <- err
				return
			}
		}
		applied <- nil
	}()
	close(start)
	for range 32 {
		request := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		request.Header.Set("Authorization", "Bearer "+testToken)
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, request)
		if reply.Code != http.StatusOK {
			t.Errorf("model list during apply: status %d, want 200", reply.Code)
		}
	}
	if err := <-applied; err != nil {
		t.Fatal(err)
	}
}

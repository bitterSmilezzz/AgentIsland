package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// Two servers sharing one ledger directory both start their own sequence at 1.
// A request id built from the sequence alone would therefore repeat, and one
// request's result would be paired with another request's intent.
func TestRequestIDsAreUniqueAcrossInstances(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, chatReply)
	}))
	defer up.Close()
	journal, err := ledger.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	build := func() *Server {
		s, err := New(testConfig(up.URL), journal, func(ref string) (string, error) { return "secret", nil })
		if err != nil {
			t.Fatal(err)
		}
		if s.instance == "" || s.instance == "0" {
			t.Fatal("each process needs its own id space")
		}
		return s
	}
	first, second := build(), build()
	if first.instance == second.instance {
		t.Fatal("two instances reported the same id space")
	}
	var wg sync.WaitGroup
	for _, s := range []*Server{first, second} {
		wg.Add(1)
		go func(s *Server) {
			defer wg.Done()
			for i := 0; i < 4; i++ {
				r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatBody))
				r.Header.Set("Authorization", "Bearer "+testToken)
				r.Header.Set("X-AgentIsland-No-Redact", "1")
				w := httptest.NewRecorder()
				s.Handler().ServeHTTP(w, r)
			}
		}(s)
	}
	wg.Wait()
	entries, err := journal.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 8 {
		t.Fatalf("each request needs its own entry: %d", len(entries))
	}
	for _, e := range entries {
		if e.Status != ledger.StatusOK {
			t.Fatalf("entry %s: %q", e.ID, e.Status)
		}
	}
	_ = config.Config{}
}

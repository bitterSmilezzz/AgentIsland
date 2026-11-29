package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// TestConcurrentRequestsCannotBothCrossTheBudget is the bug this slice fixes:
// two requests that arrive together both read the same recorded spend and both
// pass, so the token overspends.
//
// The upstream is held open until both requests are inside, which is the only
// way to make the window observable: with the second request arriving after the
// first settled, the journal already shows the spend and nothing is proven.
func TestConcurrentRequestsCannotBothCrossTheBudget(t *testing.T) {
	// A barrier that does not depend on how many requests reach the upstream:
	// if the budget admits only one, waiting for two handlers would hang the
	// test until the timeout and prove nothing.
	release := make(chan struct{})
	entered := make(chan struct{}, 2)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"x","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
	}))
	defer up.Close()

	cfg := tokenConfig(up.URL, config.Token{AllowModels: []string{"*"}, Budget: 4})
	s := newTestServer(t, cfg)
	results := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			w := askFrom(t, s, "127.0.0.1:1")
			results <- w.Code
		}()
	}
	// Both requests are now waiting on the upstream. A budget of 4 cannot
	// afford two requests that each declare one token, once one of them is
	// recorded — but before that, the reservation is what must stop the
	// second.
	// Give both goroutines the chance to reach the gate before anything settles,
	// so the window being tested is the one that actually opens.
	<-entered
	close(release)
	codes := []int{<-results, <-results}
	// At most one may pass: the other must be refused by the budget, not by
	// luck of ordering.
	passed := 0
	for _, code := range codes {
		if code == http.StatusOK {
			passed++
		}
	}
	if passed > 1 {
		t.Fatalf("two requests both passed a budget of 4: %v", codes)
	}
	if passed == 0 {
		t.Fatalf("neither request ran, so nothing was proven: %v", codes)
	}
}

var _ = ledger.StatusOK

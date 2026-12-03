package server

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentisland.local/core/gateway/ledger"
)

// TestShutdownDrainsAnInFlightRequest pins what a terminating signal does to a
// request that has already reached the upstream.
//
// The property, and the reason this is not covered by the handler-level tests:
// Shutdown stops accepting new connections but must let the request it already
// accepted finish. Cutting the connection would return a transport error to a
// caller whose upstream call was already billed, and the ledger would record an
// interrupted request that actually completed.
//
// The test needs a real listener and a real socket: httptest.NewRecorder()
// never touches the accept loop, so no drain behaviour exists to observe.
func TestShutdownDrainsAnInFlightRequest(t *testing.T) {
	slowUpstream := httptestServer(t, 1500*time.Millisecond)
	cfg := testConfig(slowUpstream)
	cfg.Listen.Host = "127.0.0.1"
	cfg.Listen.Port = 18371
	ledgerDir := t.TempDir()
	srv := newTestServerIn(t, cfg, ledgerDir)

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve() }()
	// Wait for the listener, bounded: a fixed sleep would hide a failure to
	// bind behind a connection refused from the client.
	waitListening(t, cfg.Listen.Host, cfg.Listen.Port, 2*time.Second)

	var served atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		body := strings.NewReader("{\"model\":\"m\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}]}")
		req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:18371/v1/chat/completions", body)
		if err != nil {
			t.Error(err)
			return
		}
		req.Header.Set("authorization", "Bearer "+testToken)
		req.Header.Set("content-type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("a request already accepted must not be cut by the shutdown: %v", err)
			return
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("drained request status = %d, want 200", resp.StatusCode)
		}
		served.Add(1)
	}()

	// Let the request reach the upstream, then shut down while it is in flight.
	time.Sleep(300 * time.Millisecond)
	if err := srv.Shutdown(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	<-done
	if served.Load() != 1 {
		t.Fatal("the drained request never completed")
	}
	// The ledger half of the same guarantee: a drained request is recorded as what
	// it was. Shutting down before the result is written leaves the intent alone,
	// which reads as interrupted — a different fact from "it succeeded".
	entries, err := ledger.ReadEntries(ledgerDir)
	if err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("ledger holds %d entries, want 1: the drained request was not settled", len(entries))
	}
	if entries[0].Status != ledger.StatusOK {
		t.Fatalf("drained request recorded as %q, want ok", entries[0].Status)
	}
	if entries[0].DurationMS < 1000 {
		t.Fatalf("duration %dms: the request was cut short, not drained", entries[0].DurationMS)
	}
	select {
	case err := <-serveErr:
		if err != nil && err != http.ErrServerClosed {
			t.Fatalf("serve returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after shutdown")
	}
}

// httptestServer runs an upstream that answers after delay.
func httptestServer(t *testing.T, delay time.Duration) string {
	t.Helper()
	// The server appends the protocol path to the configured base URL, so the
	// stand-in answers on whatever path it is given instead of a fixed one.
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(delay)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","choices":[{"message":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// waitListening blocks until the address accepts a connection or the budget runs out.
func waitListening(t *testing.T, host string, port int, budget time.Duration) {
	t.Helper()
	deadline := time.Now().Add(budget)
	for {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:%d", host, port), 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("listener never came up on %s:%d: %v", host, port, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

package otlp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestReceiptCarriesTheDenominator pins the reconciliation the export could not
// support before: the receipt says how many ledger entries the aggregates were
// built from.
//
// Without it a dashboard shows "12 errors" and nobody can check that against the
// ledger, because the number of requests behind it was never sent.
func TestReceiptCarriesTheDenominator(t *testing.T) {
	var received []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	const counted = 37
	receipt, err := Export(server.URL, Snapshot{TokensTotal: 1200, EntriesCounted: counted}, time.UnixMilli(1781488800000))
	if err != nil {
		t.Fatal(err)
	}
	if receipt.EntriesCounted != counted {
		t.Fatalf("the receipt must echo the denominator: %+v", receipt)
	}
	// It must also be in the payload, or the collector cannot reconcile either.
	var payload map[string]any
	if err := json.Unmarshal(received, &payload); err != nil {
		t.Fatalf("payload must be JSON: %v", err)
	}
	if !strings.Contains(string(received), MetricEntriesCounted) {
		t.Fatalf("the payload must carry the counted metric: %s", received)
	}
}

package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"agentisland.local/core/gateway"
)

// TestImageRequestReachesTheBill is the end-to-end honesty case for per-picture
// pricing: the ledger records the picture count from the reply, and the bill
// turns that count into money. Before this, an image request was recorded with
// no usage and priced at nothing, so the most expensive endpoint in the family
// was the one the invoice could not see.
func TestImageRequestReachesTheBill(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"created":1,"data":[{"url":"https://cdn.example/a.png"},{"url":"https://cdn.example/b.png"}]}`)
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	w := endpointServe(t, s, endpointReq("/v1/images/generations", `{"model":"m","prompt":"a cat"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	entry := lastEntry(t, s)
	if entry.Usage["images"] != 2 {
		t.Fatalf("the reply produced two pictures: %+v", entry.Usage)
	}
	table, err := gateway.NewPriceTable([]gateway.Price{{Model: "*", PerImage: 7_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	bills := gateway.BillByToken(table, []gateway.BillEntry{{Token: entry.Token, Model: entry.Model, Usage: entry.Usage}})
	if len(bills) != 1 {
		t.Fatalf("one bill: %+v", bills)
	}
	if bills[0].Micro != 14_000_000 {
		t.Fatalf("two pictures at 7 each: %d", bills[0].Micro)
	}
	if bills[0].Unpriced != 0 {
		t.Fatalf("a priced model must not be counted unpriced: %+v", bills[0])
	}
}

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"agentisland.local/core/gateway"
)

// TestSpeechCharactersAreCountedInRunes pins the unit. A speech price is quoted
// per character, so counting bytes would overcharge every non-ASCII text: three
// Chinese characters are nine bytes, and a bill that read nine would be wrong by
// a factor of three.
func TestSpeechCharactersAreCountedInRunes(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte{0x49, 0x44, 0x33})
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	// Three Chinese characters plus one emoji: four characters, thirteen bytes.
	w := endpointServe(t, s, endpointReq("/v1/audio/speech", `{"model":"m","input":"你好吗🙂","voice":"alloy"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("status: %d %q", w.Code, w.Body.String())
	}
	entry := lastEntry(t, s)
	if entry.Usage["characters"] != 4 {
		t.Fatalf("characters must be runes, not bytes: %+v", entry.Usage)
	}
}

// TestSpeechWithoutInputRecordsNoCharacters pins the honesty case: a request with
// no input string states no length, so no count is written. Writing zero would
// read as "measured nothing", and the upstream refuses the request anyway.
func TestSpeechWithoutInputRecordsNoCharacters(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte{0x49})
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	endpointServe(t, s, endpointReq("/v1/audio/speech", `{"model":"m","voice":"alloy"}`))
	entry := lastEntry(t, s)
	if _, ok := entry.Usage["characters"]; ok {
		t.Fatalf("no input means no count: %+v", entry.Usage)
	}
}

// TestSpeechRequestReachesTheBill is the end-to-end money case: the ledger keeps
// the character count and the bill turns it into a charge.
func TestSpeechRequestReachesTheBill(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte{0x49})
	}))
	defer up.Close()
	s := newTestServer(t, testConfig(up.URL))
	// Ten characters.
	endpointServe(t, s, endpointReq("/v1/audio/speech", `{"model":"m","input":"0123456789","voice":"alloy"}`))
	entry := lastEntry(t, s)
	if entry.Usage["characters"] != 10 {
		t.Fatalf("ten characters: %+v", entry.Usage)
	}
	table, err := gateway.NewPriceTable([]gateway.Price{{Model: "*", CharPerM: 1_000_000}})
	if err != nil {
		t.Fatal(err)
	}
	bills := gateway.BillByToken(table, []gateway.BillEntry{{Token: entry.Token, Model: entry.Model, Usage: entry.Usage}})
	if len(bills) != 1 {
		t.Fatalf("one bill: %+v", bills)
	}
	// Ten characters at 1 unit per million rounds down to zero at this scale;
	// the point is that the quantity reached the bill and was priced, not that
	// the amount is large. A million characters is the case below.
	if bills[0].Unpriced != 0 {
		t.Fatalf("a priced model must not be counted unpriced: %+v", bills[0])
	}
	big := gateway.BillByToken(table, []gateway.BillEntry{{Token: entry.Token, Model: entry.Model, Usage: map[string]int64{"characters": 2_000_000}}})
	if big[0].Micro != 2_000_000 {
		t.Fatalf("two million characters at 1 per million: %d", big[0].Micro)
	}
}

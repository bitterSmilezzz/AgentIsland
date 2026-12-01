package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/gateway/ledger"
)

// TestLedgerWriteFailureRefusesTheRequest pins what happens when the journal
// cannot take the intent: the request is refused with 503 and nothing is sent
// upstream. Forwarding anyway would spend a real call whose cost could never be
// recorded, and the caller would have no way to tell.
//
// The failure is produced the way it happens in production — the journal
// becomes unwritable — rather than by substituting a stub, so the error path
// under test is the real one.
func TestLedgerWriteFailureRefusesTheRequest(t *testing.T) {
	upstream := newProbe(t, "up", 4, 2)
	journalDir := filepath.Join(t.TempDir(), "ledger")
	journal, err := ledger.New(journalDir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(testConfig(upstream.srv.URL), journal, func(ref string) (string, error) { return "secret", nil })
	if err != nil {
		t.Fatal(err)
	}
	// A served request first, so the journal file exists and the path is proven
	// writable before it is made read-only.
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("the healthy request must succeed: %d %q", w.Code, w.Body.String())
	}
	files, err := filepath.Glob(filepath.Join(journalDir, "ledger-*.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("expected a journal file: %v %v", files, err)
	}
	for _, path := range files {
		if err := os.Chmod(path, 0o400); err != nil {
			t.Fatal(err)
		}
		readOnly := path
		t.Cleanup(func() { _ = os.Chmod(readOnly, 0o600) })
	}
	if err := os.Chmod(journalDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(journalDir, 0o700) })

	sent := upstream.count()
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("an unwritable journal must refuse the request: %d %q", w.Code, w.Body.String())
	}
	if upstream.count() != sent {
		t.Fatalf("nothing may reach the upstream when the intent cannot be recorded: sent %d more", upstream.count()-sent)
	}
	// The refusal names the journal rather than a generic failure, so an
	// operator knows which subsystem to look at.
	if body := w.Body.String(); !strings.Contains(body, "ledger") {
		t.Fatalf("the refusal must name the ledger: %q", body)
	}
}

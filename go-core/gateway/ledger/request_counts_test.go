package ledger

import "testing"

// TestCountRequestsKeepsRequestAndAttemptSeparate pins the denominator the
// statistics and the exporter share.
func TestCountRequestsKeepsRequestAndAttemptSeparate(t *testing.T) {
	entries := []Entry{
		{ID: "a1", RequestID: "req-a", Attempt: 1, Status: StatusFailed},
		{ID: "a2", RequestID: "req-a", Attempt: 2, Status: StatusOK},
		{ID: "c1", RequestID: "req-c", Status: StatusOK, Upstream: "cache"},
		{ID: "legacy-1", Status: StatusOK},
		{ID: "legacy-2", Status: StatusOK},
	}
	counts := CountRequests(entries)
	if counts.RecordedRequests != 2 {
		t.Fatalf("two linked requests, got %+v", counts)
	}
	if counts.RecordedAttempts != 2 {
		t.Fatalf("two upstream attempts, got %+v", counts)
	}
	if counts.UnlinkedEntries != 2 {
		t.Fatalf("legacy records cannot be linked and must be reported apart: %+v", counts)
	}
}

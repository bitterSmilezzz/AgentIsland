package ledger

// RequestCounts describes the portion of a journal with explicit request IDs.
// Ingress refusals without journal entries and repeated legacy cache hits are
// outside these counts.
type RequestCounts struct {
	RecordedRequests int64 `json:"recorded_requests"`
	RecordedAttempts int64 `json:"recorded_attempts"`
	UnlinkedEntries  int64 `json:"unlinked_entries"`
}

// CountRequests counts reconciled journal entries. Each linked attempt has a
// positive ordinal, and a cache response shares its HTTP request's ID with any
// earlier attempts. Legacy entries have no usable grouping information.
func CountRequests(entries []Entry) RequestCounts {
	var counts RequestCounts
	seen := make(map[string]struct{})
	for _, entry := range entries {
		if entry.RequestID == "" {
			counts.UnlinkedEntries++
			continue
		}
		seen[entry.RequestID] = struct{}{}
		if entry.Attempt > 0 {
			counts.RecordedAttempts++
		}
	}
	counts.RecordedRequests = int64(len(seen))
	return counts
}

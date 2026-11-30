package gateway

// CacheSavings summarizes what the cache avoided, read from the journal alone.
//
// It is computed from records rather than from a runtime counter because a
// counter restarts at zero with the process and would report "no savings" after
// every restart. The journal is the record of what actually happened.
type CacheSavings struct {
	// Hits counts requests answered from cache.
	Hits int
	// Misses counts requests that reached an upstream (including failures).
	Misses int
	// Usage totals the upstream usage the hits avoided. Only hits whose stored
	// usage was recorded contribute; the rest are counted in Unrecorded.
	Usage map[string]int64
	// Unrecorded counts hits whose answer carried no usage figure. They are
	// reported separately: an unmeasured saving is not a zero saving.
	Unrecorded int
}

// HitRate is hits over all cache-eligible requests. ok is false when nothing
// was recorded, which is "not measured" rather than 0%.
func (s CacheSavings) HitRate() (float64, bool) {
	total := s.Hits + s.Misses
	if total == 0 {
		return 0, false
	}
	return float64(s.Hits) / float64(total), true
}

// Add folds one request into the tally. upstream is the journal's upstream
// field: the cache sentinel means the request was answered from a stored copy.
func (s *CacheSavings) Add(upstream, status string, usage map[string]int64) {
	if upstream == CacheUpstreamSentinel {
		s.Hits++
		if len(usage) == 0 {
			s.Unrecorded++
			return
		}
		if s.Usage == nil {
			s.Usage = map[string]int64{}
		}
		for k, v := range usage {
			s.Usage[k] += v
		}
		return
	}
	// An interrupted request produced no answer: it neither hit the cache nor
	// returned one from upstream, so counting it as a miss would make the rate
	// depend on how many requests were cut short.
	switch status {
	case "ok", "failed":
		s.Misses++
	}
}

// CacheUpstreamSentinel marks a ledger record served from cache. No upstream
// may use this name, so a real upstream can never be counted as a hit.
const CacheUpstreamSentinel = "cache"

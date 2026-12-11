package ledger

import (
	"slices"
	"strings"
)

// GW-14: request log query. The requirement asks for a query surface on the
// request log (docs/需求.md: request log query / latency percentiles / error
// rate), and the matrix names the missing cell "查询筛选". The journal already
// holds one reconciled entry per attempt — request id, model, upstream, status,
// error class, duration and usage — so what is missing is a filter, not a
// storage decision. This file adds that filter as a pure function: it reads
// nothing and writes nothing, which is what makes "what a query returns" testable
// without a journal on disk.
//
// Deliberately not here: retention, access control, and whether the query is
// exposed over HTTP. Those are policy, and inventing them here would put a
// guess into a place that later looks like a contract.

// Query selects entries. Every non-zero field is a condition, and all of them
// must hold (a query is an AND, because an OR of unrelated conditions answers a
// question nobody asked). A zero Query matches everything, which is what the
// export already means.
type Query struct {
	// SinceMS and UntilMS bound the intent time: [SinceMS, UntilMS). Half-open so
	// two adjacent windows cannot both claim one entry, which is the same boundary
	// rule the aggregation windows use.
	SinceMS int64
	UntilMS int64
	// Model matches the model actually used upstream; Requested matches what the
	// client asked for when an alias or rule rewrote it. They are different fields
	// on purpose: "requests for X" and "requests rewritten to X" are two questions.
	Model     string
	Requested string
	Upstream  string
	// Status is one of the ledger statuses; the interrupted pseudo-status means the
	// attempt never produced a result, so it is queryable like any other.
	Status Status
	// Codes are error classes. An entry matches when any one of them equals its
	// ErrorClass, so a caller can ask for "timeout and refused" in one pass.
	Codes []string
	// MinDurationMS and MaxDurationMS bound the measured attempt duration. A zero
	// attempt (interrupted before a result was written) has no duration and is
	// excluded by any non-zero bound rather than treated as fast.
	MinDurationMS int64
	MaxDurationMS int64
}

// QueryEntries applies the filter and returns the matching entries in the order
// they were given, which is the journal order.
func QueryEntries(entries []Entry, query Query) []Entry {
	var out []Entry
	for _, entry := range entries {
		if matches(entry, query) {
			out = append(out, entry)
		}
	}
	return out
}

func matches(entry Entry, query Query) bool {
	if query.SinceMS != 0 && entry.AtMS < query.SinceMS {
		return false
	}
	if query.UntilMS != 0 && entry.AtMS >= query.UntilMS {
		return false
	}
	if query.Model != "" && entry.Model != query.Model {
		return false
	}
	if query.Requested != "" && entry.Requested != query.Requested {
		return false
	}
	if query.Upstream != "" && entry.Upstream != query.Upstream {
		return false
	}
	if query.Status != "" && entry.Status != query.Status {
		return false
	}
	if len(query.Codes) > 0 && !slices.ContainsFunc(query.Codes, func(code string) bool {
		return strings.EqualFold(code, entry.ErrorClass)
	}) {
		return false
	}
	if query.MinDurationMS != 0 || query.MaxDurationMS != 0 {
		// An interrupted attempt never wrote a result, so it has no duration. A
		// bound is a claim about a measured duration, and "we did not measure" is
		// not a value inside any range.
		if entry.Status == StatusInterrupted {
			return false
		}
		if query.MinDurationMS != 0 && entry.DurationMS < query.MinDurationMS {
			return false
		}
		if query.MaxDurationMS != 0 && entry.DurationMS > query.MaxDurationMS {
			return false
		}
	}
	return true
}

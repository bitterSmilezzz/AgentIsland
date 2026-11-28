package tokens

import (
	"sort"
)

// ContextRow is one recorded conversation context in the report.
type ContextRow struct {
	AgentID        string  `json:"agent_id"`
	AgentName      string  `json:"agent_name"`
	Provider       *string `json:"provider"`
	RequestedModel *string `json:"requested_model"`
	Tokens         int64   `json:"tokens"`
}

// ContextReport states how much of the last-day usage can be attributed to a
// recorded conversation context. It never names an endpoint or an account.
type ContextReport struct {
	MatchedTokens      int64        `json:"matched_tokens"`
	UnmatchedTokens    int64        `json:"unmatched_tokens"`
	OtherMatchedTokens int64        `json:"other_matched_tokens"`
	Rows               []ContextRow `json:"rows"`
}

// ContextRowLimit caps the reported rows so one agent cannot flood the panel.
const ContextRowLimit = 32

// BuildContextReport groups the matched tokens by context and reports the
// unmatched remainder. The caller supplies the agent identity because the
// context itself does not carry it.
func BuildContextReport(agentID, agentName string, total int64, counts map[ContextKey]int64) ContextReport {
	type keyed struct {
		key    ContextKey
		tokens int64
	}
	entries := make([]keyed, 0, len(counts))
	for key, tokens := range counts {
		if tokens > 0 {
			entries = append(entries, keyed{key: key, tokens: tokens})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].tokens != entries[j].tokens {
			return entries[i].tokens > entries[j].tokens
		}
		if entries[i].key.Provider != entries[j].key.Provider {
			return entries[i].key.Provider < entries[j].key.Provider
		}
		return entries[i].key.RequestedModel < entries[j].key.RequestedModel
	})
	rows := make([]ContextRow, 0, len(entries))
	var other int64
	for index, entry := range entries {
		if index >= ContextRowLimit {
			other += entry.tokens
			continue
		}
		row := ContextRow{AgentID: agentID, AgentName: agentName, Tokens: entry.tokens}
		if entry.key.Provider != "" {
			value := entry.key.Provider
			row.Provider = &value
		}
		if entry.key.RequestedModel != "" {
			value := entry.key.RequestedModel
			row.RequestedModel = &value
		}
		rows = append(rows, row)
	}
	matched := other
	for _, row := range rows {
		matched += row.Tokens
	}
	return ContextReport{
		MatchedTokens:      matched,
		UnmatchedTokens:    total - matched,
		OtherMatchedTokens: other,
		Rows:               rows,
	}
}

func pointerText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// MergeContextReports combines the context reports of several agents.
func MergeContextReports(reports []ContextReport) ContextReport {
	merged := ContextReport{}
	for _, report := range reports {
		merged.MatchedTokens += report.MatchedTokens
		merged.UnmatchedTokens += report.UnmatchedTokens
		merged.OtherMatchedTokens += report.OtherMatchedTokens
		merged.Rows = append(merged.Rows, report.Rows...)
	}
	sort.SliceStable(merged.Rows, func(i, j int) bool {
		if merged.Rows[i].Tokens != merged.Rows[j].Tokens {
			return merged.Rows[i].Tokens > merged.Rows[j].Tokens
		}
		if merged.Rows[i].AgentID != merged.Rows[j].AgentID {
			return merged.Rows[i].AgentID < merged.Rows[j].AgentID
		}
		return pointerText(merged.Rows[i].Provider) < pointerText(merged.Rows[j].Provider)
	})
	if len(merged.Rows) > ContextRowLimit {
		for _, row := range merged.Rows[ContextRowLimit:] {
			merged.OtherMatchedTokens += row.Tokens
		}
		merged.Rows = merged.Rows[:ContextRowLimit]
	}
	merged.MatchedTokens = 0
	for _, row := range merged.Rows {
		merged.MatchedTokens += row.Tokens
	}
	merged.MatchedTokens += merged.OtherMatchedTokens
	return merged
}

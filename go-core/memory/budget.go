package memory

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Budget bounds how much remembered text goes into one prompt.
//
// It is counted in estimated tokens rather than bytes: a byte is not a token,
// and a budget that measured bytes would fit twice as much Chinese text as
// English for the same number. The estimate is deliberately conservative — one
// token per ASCII word-or-punctuation and one per three CJK characters — because
// under-counting silently overflows the real context window, which is the
// failure a budget exists to prevent.
type Budget struct {
	// Tokens is the ceiling for the selected text.
	Tokens int
}

// Selection is what a budgeted recall returns.
type Selection struct {
	Entries []Entry
	// Dropped counts entries that were eligible but did not fit. Reporting it
	// matters: a caller that sees 40 dropped knows its query was too broad,
	// while one that sees 0 dropped knows it saw everything.
	Dropped int
	// Estimated is the estimate of the entries actually selected.
	Estimated int
	// OverBudget is true when even the newest single entry exceeds the budget.
	// The entry is still returned: a budget that returns nothing can only be
	// satisfied by raising it, and the caller needs to know which case it is.
	OverBudget bool
}

// EstimateTokens approximates the token cost of text.
//
// ASCII runs of letters or digits count one; punctuation and other ASCII one
// each; every three CJK characters count one. Whitespace is free, matching how
// tokenizers collapse it. An empty string costs nothing.
func EstimateTokens(text string) int {
	tokens, run := 0, 0
	flush := func() {
		if run > 0 {
			tokens++
			run = 0
		}
	}
	cjk := 0
	flushCJK := func() {
		if cjk > 0 {
			tokens += (cjk + 2) / 3
			cjk = 0
		}
	}
	for _, r := range text {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			flush()
			flushCJK()
		case isCJK(r):
			flush()
			cjk++
		case r < utf8.RuneSelf && (r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'):
			flushCJK()
			run++
		default:
			flush()
			flushCJK()
			tokens++
		}
	}
	flush()
	flushCJK()
	return tokens
}

func isCJK(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFF60)
}

// Fit selects entries newest-first until the budget runs out.
//
// Ordering is by recency, not by score, because there is no score: this store
// does not rank. The newest note is the one a caller is most likely to need,
// and stopping at the budget keeps the selection deterministic — the same
// store and the same budget always produce the same set.
//
// An unlimited budget (Tokens <= 0) takes everything and reports no drops.
func Fit(entries []Entry, budget Budget) Selection {
	if budget.Tokens <= 0 {
		return Selection{Entries: entries}
	}
	selected := make([]Entry, 0, len(entries))
	total := 0
	dropped := 0
	overBudget := false
	for _, entry := range entries {
		cost := EstimateTokens(entry.Text)
		if len(selected) == 0 && cost > budget.Tokens {
			// The very first (newest) entry does not fit. Returning nothing would
			// leave the caller with an empty context and no explanation; the
			// honest answer is that one entry exceeds the budget.
			selected = append(selected, entry)
			total = cost
			overBudget = true
			continue
		}
		if total+cost > budget.Tokens {
			dropped++
			continue
		}
		selected = append(selected, entry)
		total += cost
	}
	return Selection{Entries: selected, Dropped: dropped, Estimated: total, OverBudget: overBudget}
}

// Describe renders one selection as the one-line summary a caller can show.
func (s Selection) Describe() string {
	var parts []string
	parts = append(parts, fmt.Sprintf("%d entries", len(s.Entries)))
	parts = append(parts, fmt.Sprintf("~%d tokens", s.Estimated))
	if s.Dropped > 0 {
		parts = append(parts, fmt.Sprintf("%d dropped", s.Dropped))
	}
	if s.OverBudget {
		parts = append(parts, "newest entry exceeds the budget")
	}
	return strings.Join(parts, ", ")
}

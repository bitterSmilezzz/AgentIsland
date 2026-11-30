package memory

import "testing"

// TestEstimateTokensCountsRunsAndCJK pins the estimate shape: ASCII words count
// once per run, CJK counts one per three characters, whitespace is free.
func TestEstimateTokensCountsRunsAndCJK(t *testing.T) {
	cases := map[string]int{
		"":                         0,
		"hello world":              2,
		"hello":                    1,
		"   ":                      0,
		"a, b":                     3, // two words plus the comma
		"\u4e2d\u6587":             1, // two CJK characters round up to one
		"\u4e2d\u6587\u6d4b":       1, // three
		"\u4e2d\u6587\u6d4b\u8bd5": 2, // four round up to two
	}
	for text, want := range cases {
		if got := EstimateTokens(text); got != want {
			t.Fatalf("%q: got %d want %d", text, got, want)
		}
	}
}

// TestFitStopsAtTheBudget pins the core rule: newest first, stop when the next
// entry would exceed the budget, and say how many were dropped.
func TestFitStopsAtTheBudget(t *testing.T) {
	entries := []Entry{
		{ID: "newest", Text: "one two three"},   // 3 tokens
		{ID: "middle", Text: "four five"},       // 2 tokens
		{ID: "oldest", Text: "six seven eight"}, // 3 tokens
	}
	sel := Fit(entries, Budget{Tokens: 5})
	if len(sel.Entries) != 2 || sel.Entries[0].ID != "newest" || sel.Entries[1].ID != "middle" {
		t.Fatalf("selection: %+v", sel)
	}
	if sel.Estimated != 5 || sel.Dropped != 1 || sel.OverBudget {
		t.Fatalf("accounting: %+v", sel)
	}
}

// TestFitWithoutBudgetTakesEverything pins the "no budget" case: nothing is
// dropped and nothing is estimated.
func TestFitWithoutBudgetTakesEverything(t *testing.T) {
	entries := []Entry{{ID: "a", Text: "x"}, {ID: "b", Text: "y"}}
	for _, tokens := range []int{0, -1} {
		sel := Fit(entries, Budget{Tokens: tokens})
		if len(sel.Entries) != 2 || sel.Dropped != 0 || sel.Estimated != 0 || sel.OverBudget {
			t.Fatalf("tokens=%d: %+v", tokens, sel)
		}
	}
}

// TestFitReportsTheNewestEntryOverBudget pins the honest answer when nothing
// fits: the entry is still returned and the reason is named. Returning nothing
// would leave the caller with an empty context and no explanation.
func TestFitReportsTheNewestEntryOverBudget(t *testing.T) {
	entries := []Entry{{ID: "big", Text: "one two three four five six seven"}}
	sel := Fit(entries, Budget{Tokens: 2})
	if len(sel.Entries) != 1 || sel.Entries[0].ID != "big" {
		t.Fatalf("the newest entry must still be returned: %+v", sel)
	}
	if !sel.OverBudget || sel.Estimated != 7 {
		t.Fatalf("over budget accounting: %+v", sel)
	}
}

// TestFitIsDeterministicForTheSameInput pins that the same store and budget
// always produce the same set: a budget that selected differently on each run
// would make a prompt unreproducible.
func TestFitIsDeterministicForTheSameInput(t *testing.T) {
	entries := []Entry{
		{ID: "a", Text: "one"},
		{ID: "b", Text: "two three"},
		{ID: "c", Text: "four five six"},
	}
	first := Fit(entries, Budget{Tokens: 4})
	for i := 0; i < 8; i++ {
		again := Fit(entries, Budget{Tokens: 4})
		if len(again.Entries) != len(first.Entries) {
			t.Fatalf("run %d differs: %+v vs %+v", i, again, first)
		}
		for j := range first.Entries {
			if again.Entries[j].ID != first.Entries[j].ID {
				t.Fatalf("run %d order differs: %+v vs %+v", i, again, first)
			}
		}
	}
}

// TestDescribeNamesWhatHappened pins the summary line: a caller showing it needs
// to see drops and the over-budget case, not just a count.
func TestDescribeNamesWhatHappened(t *testing.T) {
	if got := (Selection{Entries: []Entry{{}, {}}, Estimated: 12}).Describe(); got != "2 entries, ~12 tokens" {
		t.Fatalf("plain: %q", got)
	}
	if got := (Selection{Entries: []Entry{{}}, Estimated: 3, Dropped: 4}).Describe(); !containsText(got, "4 dropped") {
		t.Fatalf("drops must be named: %q", got)
	}
	if got := (Selection{Entries: []Entry{{}}, OverBudget: true}).Describe(); !containsText(got, "exceeds the budget") {
		t.Fatalf("over budget must be named: %q", got)
	}
}

func containsText(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

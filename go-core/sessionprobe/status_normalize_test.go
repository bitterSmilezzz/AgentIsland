package sessionprobe

import (
	"testing"
)

// NormalizeStatus is the first step of the "is this session waiting for the
// user?" decision: the word tables are lowercase and unpunctuated, so a status
// written as "Awaiting Approval", "awaiting_approval" or "AWAITING-APPROVAL" is
// the same word only after this mapping. Its own case was missing, which left
// the mapping's three choices unpinned — what it keeps, what it lowercases, and
// what it removes.

func TestNormalizeStatusFoldsTheWritingsOfOneWord(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"already canonical", "awaitingapproval", "awaitingapproval"},
		{"spelled with spaces", "Awaiting Approval", "awaitingapproval"},
		{"spelled with underscores", "awaiting_approval", "awaitingapproval"},
		{"spelled with hyphens", "AWAITING-APPROVAL", "awaitingapproval"},
		{"mixed case and dots", "Waiting.For.User", "waitingforuser"},
		{"digits survive", "step2_done", "step2done"},
		{"surrounding punctuation", `  "completed"  `, "completed"},
		{"empty", "", ""},
		{"punctuation only", "---", ""},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := NormalizeStatus(item.value); got != item.want {
				t.Fatalf("%q -> %q, want %q", item.value, got, item.want)
			}
		})
	}
}

func TestNormalizeStatusKeepsNonNullASCIILetters(t *testing.T) {
	// The mapping keeps letters rather than only a-z. That is deliberate: a
	// status written in another script should still normalise to a stable word
	// instead of collapsing to the empty string and reading as "no status at
	// all". The rule that matters here is that the function is a folding, not a
	// filter that can erase a word.
	if got := NormalizeStatus("等待确认"); got == "" {
		t.Fatal("a non-ASCII status normalised to nothing")
	}
	// And it is still a folding: the same input twice gives the same word.
	if got, again := NormalizeStatus("待定"), NormalizeStatus("待定"); got != again {
		t.Fatalf("normalisation is not stable: %q vs %q", got, again)
	}
}

func TestNormalizedWordsMatchTheTablesTheyAreComparedAgainst(t *testing.T) {
	// The word tables and this mapping are two halves of one contract: every
	// table entry must be a fixed point of the mapping, or the comparison can
	// never succeed for that word. A typo in either half — a capital, a space,
	// an underscore — would silently disable an entire signal.
	for _, table := range []struct {
		name  string
		words []string
	}{
		{"request", statusRequestWords},
		{"completed", statusCompletedWords},
	} {
		for _, word := range table.words {
			if normalized := NormalizeStatus(word); normalized != word {
				t.Fatalf("%s table entry %q is not a fixed point: normalises to %q",
					table.name, word, normalized)
			}
		}
	}
	// And the reverse direction: a writing of a table word must normalise onto
	// it, which is what makes a differently-spelled upstream status work.
	for _, word := range []string{"Awaiting Approval", "awaiting_approval", "AWAITINGAPPROVAL"} {
		normalized := NormalizeStatus(word)
		matched := false
		for _, entry := range statusRequestWords {
			if entry == normalized {
				matched = true
			}
		}
		if !matched {
			t.Fatalf("%q normalised to %q, which is in no request word", word, normalized)
		}
	}
}

func TestRequestWordsDoNotOverlapCompletedWords(t *testing.T) {
	// A status that appears in both tables would be classified by whichever
	// comparison runs first, so "done awaiting approval" and "completed" would
	// collapse into one answer. The two tables must stay disjoint.
	for _, request := range statusRequestWords {
		for _, completed := range statusCompletedWords {
			if request == completed {
				t.Fatalf("%q is in both tables", request)
			}
		}
	}
}

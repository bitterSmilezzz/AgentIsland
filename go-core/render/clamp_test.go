package render

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// clamp, UTF8Clip and FirstChars all sit on the path that builds a notification
// body for ntfy, an HTTP header title, and every message line, and none of them
// had a case of its own. The byte budget is a promise to the receiver — ntfy
// rejects the payload outright above it — so the interesting assertions are that
// the promise holds for every shape of input, that truncation never splits a
// rune, and that the first line survives when it can.

func TestUTF8ClipKeepsWholeRunesWithinTheBudget(t *testing.T) {
	// The budget is in bytes, the text is in runes. Clipping at a byte offset
	// would produce half a character, which is worse than a shorter message:
	// the receiver renders a replacement glyph, and any later string comparison
	// sees text that was never in the input.
	cases := []struct {
		name  string
		text  string
		limit int
		want  int
	}{
		{"ascii fits", "abcdef", 6, 6},
		{"ascii clipped", "abcdef", 4, 4},
		{"ascii clipped to zero", "abcdef", 0, 0},
		{"cjk fits", "中文", 6, 6},
		{"cjk one rune short", "中文", 5, 3},
		{"cjk clipped to nothing", "中文", 2, 0},
		{"mixed, boundary lands mid-rune", "a中b", 4, 4},
		{"emoji is four bytes", "🙂x", 5, 5},
		{"emoji alone clipped", "🙂", 3, 0},
		{"emoji plus ascii clipped", "🙂x", 4, 4},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			got := UTF8Clip(item.text, item.limit)
			if len(got) != item.want {
				t.Fatalf("kept %d bytes, want %d (%q)", len(got), item.want, got)
			}
			if len(got) > item.limit {
				t.Fatalf("overran the budget: %d > %d", len(got), item.limit)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("split a rune: %q", got)
			}
			// The kept prefix must be the input's own prefix, not a rewrite.
			if !strings.HasPrefix(item.text, got) {
				t.Fatalf("output is not a prefix of the input: %q", got)
			}
		})
	}
}

func TestFirstCharsCountsRunesNotBytes(t *testing.T) {
	// The caller uses this to keep a message short for display. Counting bytes
	// would cut a Chinese sentence at roughly a third of the intended length,
	// and the visible result would depend on the language rather than on the
	// configured limit.
	if got := FirstChars("中文测试", 2); got != "中文" {
		t.Fatalf("two runes: %q", got)
	}
	if got := FirstChars("abcdef", 3); got != "abc" {
		t.Fatalf("ascii: %q", got)
	}
	if got := FirstChars("short", 99); got != "short" {
		t.Fatalf("under the limit must be unchanged: %q", got)
	}
	// A limit of zero yields nothing rather than a panic, and a negative limit
	// is not a request to keep everything.
	if got := FirstChars("anything", 0); got != "" {
		t.Fatalf("zero limit: %q", got)
	}
}

func buildCapped(t *testing.T, body, title string) capped {
	t.Helper()
	return clamp(Message{Title: title, Body: body}, "http://127.0.0.1/notify")
}

func TestClampHoldsTheByteBudgetForEveryShape(t *testing.T) {
	// This is the case that was missing, and the defect it would have caught:
	// a first line longer than the budget used to be emitted whole, with room
	// clamped to zero, so the assembled body overran the limit by exactly the
	// head's excess. The channel rejects the whole payload in that case, so the
	// agent's notification silently never arrives.
	shapes := []struct {
		name string
		body string
	}{
		{"short", "one line"},
		{"exactly at the limit", strings.Repeat("a", NTFYByteLimit)},
		{"one byte over", strings.Repeat("a", NTFYByteLimit+1)},
		{"long first line, one more", strings.Repeat("h", NTFYByteLimit+500) + "\nrest"},
		{"long first line, many more", strings.Repeat("h", NTFYByteLimit*2) + "\n" + strings.Repeat("r", NTFYByteLimit*2)},
		{"many short lines", strings.Repeat("line\n", NTFYByteLimit/2)},
		{"cjk only", strings.Repeat("▓", NTFYByteLimit)},
		{"cjk with newlines", strings.Repeat("中文内容\n", NTFYByteLimit)},
		{"emoji heavy", strings.Repeat("🙂", NTFYByteLimit)},
	}
	for _, item := range shapes {
		t.Run(item.name, func(t *testing.T) {
			result := buildCapped(t, item.body, "title")
			if len(result.body) > NTFYByteLimit {
				t.Fatalf("body overran the budget: %d > %d", len(result.body), NTFYByteLimit)
			}
			if !utf8.ValidString(result.body) {
				t.Fatalf("the clipped body is not valid UTF-8")
			}
			if result.url == "" {
				t.Fatal("the target was dropped")
			}
		})
	}
}

func TestClampKeepsTheFirstLineWhenItFits(t *testing.T) {
	// Truncation exists to protect the first line — which agent, which state —
	// because that is the part that must arrive. So the head must come through
	// byte-for-byte whenever it can, and the tail is what gets clipped.
	head := "Codex · 需要确认"
	tail := strings.Repeat("detail ", NTFYByteLimit)
	result := buildCapped(t, head+"\n"+tail, "title")
	if !strings.HasPrefix(result.body, head+"\n") {
		t.Fatalf("the first line was not preserved: %q", result.body[:min(len(result.body), 40)])
	}
	// And the room left for the tail is what remains of the budget.
	if len(result.body) > NTFYByteLimit {
		t.Fatalf("body overran the budget: %d", len(result.body))
	}
}

func TestClampClipsTheTitleToTheHeaderBudget(t *testing.T) {
	// The title travels as an HTTP header, so the 255 byte bound is a
	// transport limit rather than a display choice, and the value must stay
	// pure ASCII because implementations such as URLSession drop raw non-ASCII.
	result := buildCapped(t, "body", strings.Repeat("中", 400))
	if len(result.title) > 255 {
		t.Fatalf("title overran the header budget: %d", len(result.title))
	}
	for _, c := range result.title {
		if c > 0x7e || (c < 0x20) {
			t.Fatalf("title is not pure ASCII: %q", result.title)
		}
	}
	if !utf8.ValidString(result.title) {
		t.Fatal("title is not valid UTF-8")
	}
}

func TestClampIsANoopBelowTheLimit(t *testing.T) {
	// Below the budget the function must not touch the text at all: a
	// notification that arrives with its text rewritten is worse than one that
	// is short, and any reformatting here would be invisible to the caller.
	body := "line one\nline two\n\nline four"
	result := buildCapped(t, body, "A title")
	if result.body != body {
		t.Fatalf("a short body was rewritten: %q", result.body)
	}
}

package textguard

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestControlCharactersAreStrippedButLayoutIsKept(t *testing.T) {
	out, err := SanitizeText("a\x1b[31mred\x00b\rc\nd\te\u009b1f", 100)
	if err != nil {
		t.Fatal(err)
	}
	if out != "a[31mredbc\nd\te1f" {
		t.Fatalf("got %q", out)
	}
	// C1 and BOM are invisible; ZWSP (U+200B) has layout use and is kept.
	out, err = SanitizeText("可\u0085见\u200b\ufeff文本", 100)
	if err != nil {
		t.Fatal(err)
	}
	if out != "可见\u200b文本" {
		t.Fatalf("got %q", out)
	}
}

func TestBidirectionalOverridesAreRejectedNotCleaned(t *testing.T) {
	for _, hostile := range []string{
		"\u202Edlrow olleh",
		"允许\u2066x\u2069",
		"\u202Ahidden",
	} {
		if _, err := SanitizeText(hostile, 100); !errors.Is(err, ErrBidirectionalOverride) {
			t.Fatalf("%q must be rejected whole, got %v", hostile, err)
		}
	}
}

func TestSanitizeTruncationCountsCharactersNotBytes(t *testing.T) {
	text := strings.Repeat("字", 50)
	out, err := SanitizeText(text, 20)
	if err != nil {
		t.Fatal(err)
	}
	if utf8.RuneCountInString(out) != 20 {
		t.Fatalf("rune count = %d", utf8.RuneCountInString(out))
	}
	if out != strings.Repeat("字", 20) {
		t.Fatalf("got %q", out)
	}
}

func TestEmptyAndOrdinaryTextPassThrough(t *testing.T) {
	if out, err := SanitizeText("", 10); err != nil || out != "" {
		t.Fatalf("%q %v", out, err)
	}
	out, err := SanitizeText("普通中文 text 123\n\t", 10)
	if err != nil {
		t.Fatal(err)
	}
	if out != "普通中文 text " {
		t.Fatalf("got %q", out)
	}
}

func TestLimitsAndZeroBudget(t *testing.T) {
	if AgentLimit != 120 || MessageLimit != 2000 || DetailLimit != 4000 {
		t.Fatalf("limits changed: %d %d %d", AgentLimit, MessageLimit, DetailLimit)
	}
	if out, err := SanitizeText("abc", 0); err != nil || out != "" {
		t.Fatalf("zero budget must yield empty: %q %v", out, err)
	}
	// DEL (0x7f) is a control character and is stripped.
	if out, _ := SanitizeText("a\x7fb", 10); out != "ab" {
		t.Fatalf("DEL must be stripped: %q", out)
	}
}

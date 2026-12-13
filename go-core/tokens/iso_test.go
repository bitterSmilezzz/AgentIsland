package tokens

import (
	"testing"
	"time"
)

// ParseISOMillis is what turns a stored token record's date into the timestamp
// every table and chart is keyed on. It refuses text it cannot read, but it
// does NOT range-check the numbers: the civil-date formula happily maps month
// 99 or hour 99 to some day, so a corrupted record becomes a plausible-looking
// instant instead of an unknown one.
//
// That is the behaviour this test pins — the current contract, not an endorsement.
// Whether such a record should instead be refused (and treated as "unknown",
// like every other unreadable field in this build) is an open product decision:
// the archived Rust implementation used the same formula, so changing it here
// would move the two implementations apart without a stated reason.
func TestParseISOMillisKeepsItsCurrentContract(t *testing.T) {
	cases := []struct {
		in   string
		want int64
		ok   bool
	}{
		{"2026-01-01T00:00:00Z", 1767225600000, true},
		{"2026-04-05T06:07:08Z", 1775369228000, true},
		{"2026-04-05T06:07:08.123Z", 1775369228000, true},
		{"2026-04-05T06:07:08+00:00", 1775369228000, true},
		{"2026-04-05T06:07", 1775369220000, true},
	}
	for _, tc := range cases {
		got := ParseISOMillis(tc.in)
		if !tc.ok {
			if got != nil {
				t.Fatalf("%s: want nil, got %d", tc.in, *got)
			}
			continue
		}
		if got == nil || *got != tc.want {
			t.Fatalf("%s: got %v, want %d", tc.in, got, tc.want)
		}
	}
}

// Text that is not a date at all must be unknown, never a fabricated instant.
func TestParseISOMillisRefusesUnreadableText(t *testing.T) {
	for _, in := range []string{
		"", "   ", "2026", "2026-01", "not a date", "2026-01-01", "2026-01-01T", "2026-01-01Txx:yy",
		"2026-1a-01T00:00:00Z",
		// A date that splits into two parts is not a date. Only the three-part
		// form is accepted; a two-part one would otherwise reach daysFromCivil
		// with a zero day and land on the last day of the previous month.
		"2026-01T00:00:00Z",
		// The day field gets the same treatment as the month: a non-number is
		// unreadable text, not a zero. Without this case, dropping the day
		// check from the parse kept the whole package green.
		"2026-01-1xT00:00:00Z",
	} {
		if got := ParseISOMillis(in); got != nil {
			t.Fatalf("%q: want nil, got %d", in, *got)
		}
	}
}

// The range-check gap, written down so it cannot be mistaken for a validation:
// these four all produce an instant today. The case only records it; see the
// comment above for why changing it is a decision, not a fix.
func TestParseISOMillisDoesNotRangeCheckFields(t *testing.T) {
	for _, in := range []string{"2026-13-01T00:00:00Z", "2026-01-32T00:00:00Z", "2026-01-01T25:00:00Z", "2026-99-99T99:99:99Z"} {
		if got := ParseISOMillis(in); got == nil {
			t.Fatalf("%q: the current contract accepts it, so the test expected an instant", in)
		}
	}
	/* A month of 13 lands in the next year: the formula rolls it forward instead
	 * of refusing, which is exactly the silent shift this record is about. */
	rolled := ParseISOMillis("2026-13-01T00:00:00Z")
	if rolled == nil {
		t.Fatal("expected an instant")
	}
	if got := time.UnixMilli(*rolled).UTC().Format("2006-01-02"); got != "2027-01-01" {
		t.Fatalf("month 13 rolled to %s; the record says it rolls forward, so this documents a change", got)
	}
}

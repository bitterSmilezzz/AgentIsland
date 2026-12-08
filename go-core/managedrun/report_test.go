package managedrun

import (
	"strings"
	"testing"
)

func TestTheThreeDeclaredSentencesParse(t *testing.T) {
	if got, ok := ParseReport("HB 3\n"); !ok || got.Kind != ReportHeartbeat || got.ClaimVersion != 3 {
		t.Fatalf("heartbeat: %+v %v", got, ok)
	}
	if got, ok := ParseReport("RESULT 3 ok"); !ok || got.Kind != ReportSucceeded || got.ClaimVersion != 3 {
		t.Fatalf("success: %+v %v", got, ok)
	}
	got, ok := ParseReport("RESULT 3 failed the upstream refused the connection")
	if !ok || got.Kind != ReportFailed || got.Detail != "the upstream refused the connection" {
		t.Fatalf("failure: %+v %v", got, ok)
	}
	got, ok = ParseReport("RESULT 3 failed")
	if !ok || got.Kind != ReportFailed || got.Detail != "" {
		t.Fatalf("failure without a reason: %+v %v", got, ok)
	}
}

func TestAnythingElseIsRefusedWhole(t *testing.T) {
	bad := []string{"", "HB", "HB 3 extra", "HB  3", "RESULT 3", "RESULT 3 ok extra", "RESULT 3 maybe", "HELLO 3", "hb 3", "HB 0x3", "HB -3", "HB 3.0"}
	for _, line := range bad {
		if got, ok := ParseReport(line); ok {
			t.Fatalf("%q was accepted as %+v", line, got)
		}
	}
}

func TestClaimVersionsRefuseZeroAndLeadingZeroes(t *testing.T) {
	for _, line := range []string{"HB 0", "HB 03", "RESULT 00 ok", "RESULT 010 failed x"} {
		if _, ok := ParseReport(line); ok {
			t.Fatalf("%q was accepted", line)
		}
	}
	if _, ok := ParseReport("HB 10"); !ok {
		t.Fatal("a plain decimal claim must parse")
	}
}

func TestAnOversizedLineIsRefusedBeforeParsing(t *testing.T) {
	if _, ok := ParseReport("HB " + strings.Repeat("9", MaxReportBytes)); ok {
		t.Fatal("a line past the ceiling must be refused")
	}
}

func TestATrailingNewlineIsNotPartOfTheSentence(t *testing.T) {
	for _, suffix := range []string{"", "\n", "\r\n"} {
		if _, ok := ParseReport("HB 7" + suffix); !ok {
			t.Fatalf("suffix %q changed the parse", suffix)
		}
	}
}

package managedrun

import (
	"strconv"
	"strings"
)

// A runner talks back along one deliberately poor line protocol, so the parser
// stays small. Three sentences, nothing else:
//
//	HB <claim_version>
//	RESULT <claim_version> ok
//	RESULT <claim_version> failed <detail>
//
// Not JSON: the more general the parser, the bigger the surface. Every line either
// matches the table exactly or is refused whole — never "best effort".
//
// Every sentence carries the claim version because a machine that went offline
// and was replaced still holds its pipe and can still speak. Without the version
// the previous machine's word could not be told from the current one's.

// MaxReportBytes is the ceiling for one line: heartbeats are short, a failure
// detail gets plenty of room.
const MaxReportBytes = 8 * 1024

// ReportKind says which of the three sentences a line carried.
type ReportKind string

const (
	ReportHeartbeat ReportKind = "heartbeat"
	ReportSucceeded ReportKind = "succeeded"
	ReportFailed    ReportKind = "failed"
)

// Report is one parsed line. ClaimVersion is always present: it is the only
// thing that separates the current executor from a stale one.
type Report struct {
	Kind         ReportKind
	ClaimVersion uint64
	Detail       string
}

// ParseReport reads one line. Anything that does not match the protocol returns
// false, and the caller must fail closed.
func ParseReport(line string) (Report, bool) {
	trimmed := strings.TrimRight(line, "\r\n")
	if trimmed == "" || len(trimmed) > MaxReportBytes {
		return Report{}, false
	}
	parts := strings.Split(trimmed, " ")
	switch parts[0] {
	case "HB":
		if len(parts) != 2 {
			return Report{}, false
		}
		claim, ok := parseClaim(parts[1])
		if !ok {
			return Report{}, false
		}
		return Report{Kind: ReportHeartbeat, ClaimVersion: claim}, true
	case "RESULT":
		if len(parts) < 3 {
			return Report{}, false
		}
		claim, ok := parseClaim(parts[1])
		if !ok {
			return Report{}, false
		}
		switch parts[2] {
		case "ok":
			/* A trailing word makes "RESULT 3 ok" ambiguous with a detail, so a
			 * longer line is refused rather than read as ok. */
			if len(parts) != 3 {
				return Report{}, false
			}
			return Report{Kind: ReportSucceeded, ClaimVersion: claim}, true
		case "failed":
			/* The detail may be empty: a failure whose reason cannot be stated is
			 * still a failure and must be recorded. */
			return Report{Kind: ReportFailed, ClaimVersion: claim, Detail: strings.TrimSpace(strings.Join(parts[3:], " "))}, true
		}
	}
	return Report{}, false
}

// parseClaim accepts decimal notation only, without a leading zero: `03` and `3`
// are the same number written two ways, which means two senders, and that
// divergence is stopped at the door. Zero is not a claim version.
func parseClaim(text string) (uint64, bool) {
	if text == "" || len(text) > 20 {
		return 0, false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	if len(text) > 1 && text[0] == '0' {
		return 0, false
	}
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil || value == 0 {
		return 0, false
	}
	return value, true
}

// ReportRefusal says why a line was rejected, kept in classes so a report can
// tell "the protocol is wrong" from "that machine is out of date".
type ReportRefusal string

const (
	ReportMalformed  ReportRefusal = "runner_report_malformed"
	ReportStaleClaim ReportRefusal = "runner_report_stale_claim"
	ReportLate       ReportRefusal = "runner_report_late"
	ReportWrongStage ReportRefusal = "runner_report_wrong_stage"
)

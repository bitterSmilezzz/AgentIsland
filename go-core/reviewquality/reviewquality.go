// Package reviewquality judges how solid a review report is. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/review_quality.rs.
//
// The closed loop (read-only, binding, identity separation, re-review, dual
// gate) was already pinned by task06.reviewloop; what was missing is what
// makes a review verdict count: coverage of every key file, findings graded by
// severity, a verdict that does not contradict its findings, re-review that
// re-covers changed files, and an independent reviewer.
//
// Pure functions only.
package reviewquality

// Severity is how severe a finding is.
type Severity string

const (
	SeverityHint       Severity = "hint"
	SeveritySuggestion Severity = "suggestion"
	SeverityBlocking   Severity = "blocking"
)

// Finding is one review finding.
type Finding struct {
	File     string
	Severity Severity
	Note     string
}

// Verdict is the review's conclusion.
type Verdict string

const (
	VerdictPass   Verdict = "pass"
	VerdictRevise Verdict = "revise"
	VerdictReject Verdict = "reject"
)

// ReviewReport is one review report.
type ReviewReport struct {
	Reviewer      string
	ReviewerModel string
	Author        string
	CoveredFiles  []string
	Findings      []Finding
	Verdict       Verdict
}

// QualityRefusal is a fixed refusal code.
type QualityRefusal string

const (
	RefusalNotIndependent             QualityRefusal = "not_independent"
	RefusalCoverageIncomplete         QualityRefusal = "coverage_incomplete"
	RefusalVerdictContradictsFindings QualityRefusal = "verdict_contradicts_findings"
	RefusalStaleCoverage              QualityRefusal = "stale_coverage"
)

// Assess decides whether a report is a valid review. keyFiles are the files
// the change touches (all must be covered); changedSinceReview are the files
// touched after the previous review (they must be re-covered).
func Assess(report *ReviewReport, keyFiles, changedSinceReview []string) QualityRefusal {
	// ① Independence: same identity or same model counts as self-review.
	if report.Reviewer == report.Author || report.ReviewerModel == report.Author {
		return RefusalNotIndependent
	}
	// ② Coverage: every key file must be covered.
	for _, file := range keyFiles {
		if !covered(report.CoveredFiles, file) {
			return RefusalCoverageIncomplete
		}
	}
	// ④ Re-review coverage: a changed file must be covered by this review.
	for _, file := range changedSinceReview {
		if !covered(report.CoveredFiles, file) {
			return RefusalStaleCoverage
		}
	}
	// ③ Verdict and findings must agree: blocking findings mean not pass.
	if hasBlocking(report.Findings) && report.Verdict == VerdictPass {
		return RefusalVerdictContradictsFindings
	}
	return ""
}

func covered(files []string, needle string) bool {
	for _, f := range files {
		if f == needle {
			return true
		}
	}
	return false
}

func hasBlocking(findings []Finding) bool {
	for _, f := range findings {
		if f.Severity == SeverityBlocking {
			return true
		}
	}
	return false
}

// VerdictCeiling is the highest verdict the findings allow: a blocking or
// suggestion-severity finding means revise, otherwise pass. (Whether a given
// verdict is self-consistent is Assess's job.)
func VerdictCeiling(findings []Finding) Verdict {
	for _, f := range findings {
		if f.Severity == SeverityBlocking || f.Severity == SeveritySuggestion {
			return VerdictRevise
		}
	}
	return VerdictPass
}

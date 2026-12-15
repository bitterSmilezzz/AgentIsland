package reviewquality

import "testing"

func report() *ReviewReport {
	return &ReviewReport{
		Reviewer: "reviewer-x", ReviewerModel: "model-b", Author: "author-y",
		CoveredFiles: []string{"src/main.rs", "src/lib.rs"},
		Findings:     nil, Verdict: VerdictPass,
	}
}

func TestASelfReviewIsNotIndependent(t *testing.T) {
	r := report()
	r.Author = "reviewer-x"
	if got := Assess(r, []string{"src/main.rs"}, nil); got != RefusalNotIndependent {
		t.Fatalf("same identity must be refused: %q", got)
	}
	r2 := report()
	r2.ReviewerModel = r2.Author
	if got := Assess(r2, []string{"src/main.rs"}, nil); got != RefusalNotIndependent {
		t.Fatalf("same model must also count as the same author: %q", got)
	}
}

func TestMissingKeyFileCoverageFailsTheReport(t *testing.T) {
	r := report()
	if got := Assess(r, []string{"src/main.rs", "src/secret.rs"}, nil); got != RefusalCoverageIncomplete {
		t.Fatalf("a missed key file must be coverage_incomplete, got %q", got)
	}
	if got := Assess(r, []string{"src/main.rs", "src/lib.rs"}, nil); got != "" {
		t.Fatalf("full coverage must pass, got %q", got)
	}
}

func TestAPassVerdictWithBlockingFindingsIsContradictory(t *testing.T) {
	r := report()
	r.Findings = append(r.Findings, Finding{File: "src/main.rs", Severity: SeverityBlocking, Note: "删了错误处理"})
	r.Verdict = VerdictPass
	if got := Assess(r, []string{"src/main.rs"}, nil); got != RefusalVerdictContradictsFindings {
		t.Fatalf("pass with blocking findings: %q", got)
	}
	r.Verdict = VerdictRevise
	if got := Assess(r, []string{"src/main.rs"}, nil); got != "" {
		t.Fatalf("revise with blocking findings must pass: %q", got)
	}
}

func TestAReReviewMustReCoverChangedFiles(t *testing.T) {
	r := report()
	if got := Assess(r, []string{"src/main.rs"}, []string{"src/changed.rs"}); got != RefusalStaleCoverage {
		t.Fatalf("a changed file not re-covered must be stale_coverage: %q", got)
	}
	if got := Assess(r, []string{"src/main.rs"}, []string{"src/main.rs"}); got != "" {
		t.Fatalf("a re-covered changed file must pass: %q", got)
	}
}

func TestTheVerdictCeilingFollowsTheMostSevereFinding(t *testing.T) {
	if got := VerdictCeiling(nil); got != VerdictPass {
		t.Fatalf("no findings: %q", got)
	}
	if got := VerdictCeiling([]Finding{{File: "a", Severity: SeverityHint}}); got != VerdictPass {
		t.Fatalf("hint does not block pass: %q", got)
	}
	for _, s := range []Severity{SeveritySuggestion, SeverityBlocking} {
		if got := VerdictCeiling([]Finding{{File: "a", Severity: s}}); got != VerdictRevise {
			t.Fatalf("%q must cap at revise, got %q", s, got)
		}
	}
	if got := VerdictCeiling([]Finding{{Severity: SeverityHint}, {Severity: SeverityBlocking}}); got != VerdictRevise {
		t.Fatalf("the most severe finding wins: %q", got)
	}
}

func TestAssessCheckOrderNeedsBothIdentityAndCoverage(t *testing.T) {
	// A report that is both self-reviewed and incomplete reports independence first.
	r := report()
	r.Author = r.Reviewer
	if got := Assess(r, []string{"missing.rs"}, nil); got != RefusalNotIndependent {
		t.Fatalf("independence is checked first: %q", got)
	}
	// Coverage is checked before the verdict contradiction.
	r2 := report()
	r2.Findings = []Finding{{Severity: SeverityBlocking}}
	if got := Assess(r2, []string{"missing.rs"}, nil); got != RefusalCoverageIncomplete {
		t.Fatalf("coverage before contradiction: %q", got)
	}
	// With empty key files and no changes a clean report passes.
	if got := Assess(report(), nil, nil); got != "" {
		t.Fatalf("empty requirements pass: %q", got)
	}
}

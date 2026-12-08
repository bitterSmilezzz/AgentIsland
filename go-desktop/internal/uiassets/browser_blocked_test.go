package uiassets

import (
	"errors"
	"os/exec"
	"testing"
)

// browserBlocked turns "the browser runtime is not installed here" into a
// skipped regression instead of a failing one.
//
// scripts/automation/browser-check.mjs exits 3 when its prerequisite (the
// lock-matched playwright package or the Chromium executable) is missing. That
// is the pipeline's own "could not run" contract, not a verdict about the code
// under test: without it the same machine reports these browser regressions as
// failures while reporting its other browser gates as blocked. Every other exit
// code still fails, so a real regression cannot hide behind this.
func browserBlocked(t *testing.T, err error, out []byte) {
	t.Helper()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 3 {
		t.Skipf("browser prerequisite unavailable; this regression did not run:\n%s", out)
	}
	t.Fatalf("browser check: %v\n%s", err, out)
}

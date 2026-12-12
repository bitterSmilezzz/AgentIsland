#!/usr/bin/env bash
# Full automation/testing framework verification. Run from anywhere.
# Commands must succeed by exit status. Profile JSON must agree with that status;
# missing external prerequisites (blocked + rc 3) remain explicitly unverified.
# This script never grants authorization or enables external-test opt-ins.
#
# The main line is Go (ADR 0046). Rust is not built, not tested and not shipped
# from this tree any more: the Rust implementation lives on the archive branch
# archive/rust-final-2026-11-29.
set -uo pipefail
REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO" || exit 2
source "$REPO/scripts/common.sh" || exit 2
if [ -z "$PYTHON_MIN" ]; then
  printf 'FAILED: Python >= 3.11 is required\n' >&2
  exit 2
fi
PY="$PYTHON_MIN"
fail=0
blocked=0
note() { printf '\n=== %s ===\n' "$1"; }
bad() { fail=1; printf 'FAILED: %s\n' "$1"; }

# Capture status before any output formatting; continue independent suites after failure.
run_suite() {
  local label="$1" allow_blocked=0 out rc
  shift
  if [ "${1:-}" = "--allow-blocked" ]; then
    allow_blocked=1
    shift
  fi
  if out=$("$@" 2>&1); then rc=0; else rc=$?; fi
  if [ "$rc" -eq 0 ]; then
    printf '%-34s passed\n' "$label"
    printf '%s\n' "$out" | tail -6
  elif [ "$rc" -eq 3 ] && [ "$allow_blocked" -eq 1 ]; then
    blocked=$((blocked + 1))
    printf '%-34s blocked (exit %s)\n' "$label" "$rc"
    printf 'UNVERIFIED: %s prerequisites unavailable; authoritative Windows CI remains required\n' "$label"
    printf '%s\n' "$out"
  else
    printf '%s\n' "$out"
    bad "$label (exit $rc)"
  fi
}

run_profile() {
  local profile="$1" allow_blocked="$2" out rc state
  shift 2
  if out=$("$PY" scripts/automation/pipeline.py --profile "$profile" "$@" 2>&1); then
    rc=0
  else
    rc=$?
  fi
  # pipeline prints a single JSON summary. Reject malformed output and text lookalikes.
  if state=$(printf '%s' "$out" | "$PY" -c '
import json, sys
try:
    summary = json.load(sys.stdin)
    state = summary.get("outcome") if isinstance(summary, dict) else None
    if state not in ("passed", "failed", "blocked"):
        raise ValueError("invalid outcome")
except (ValueError, TypeError):
    raise SystemExit(1)
print(state)
'); then
    printf '%-10s %s (exit %s)\n' "$profile" "$state" "$rc"
    case "$state:$rc:$allow_blocked" in
      passed:0:*) return ;;
      blocked:3:yes)
        blocked=$((blocked + 1))
        printf 'UNVERIFIED: %s prerequisites unavailable; see pipeline evidence\n' "$profile"
        printf '%s\n' "$out"
        return ;;
    esac
  else
    state=invalid-json
  fi
  printf '%s\n' "$out"
  bad "$profile profile ($state, exit $rc)"
}

note "Go full suite"
run_suite "Stage desktop UI" bash scripts/stage-go-ui.sh
run_suite "Go core build" go -C go-core build ./...
run_suite "Go core vet" go -C go-core vet ./...
run_suite "Go core tests" go -C go-core test -count=1 ./...
run_suite "Go desktop build" go -C go-desktop build ./...
run_suite "Go desktop vet" go -C go-desktop vet ./...
run_suite "Go desktop tests" go -C go-desktop test -count=1 ./...

note "framework meta suites"
for t in test-automation-runner test-test-registry \
         test-automation-adapters test-automation-driver test-automation-trigger \
         test-automation-lessons test-automation-lesson-kind test-automation-lesson-kinds \
         test-automation-evidence test-automation-development \
         test-framework-verifier test-automation-snapshot test-automation-candidate \
         test-automation-publish test-automation-pause test-automation-break; do
  run_suite "$t" "$PY" "scripts/$t.py"
done

note "pipeline selftest"
run_suite "selftest" "$PY" scripts/automation/selftest.py

note "scanner suite + workspace scan"
run_suite "scanner suite" bash scripts/test-scan-secrets.sh
run_suite "workspace scan" bash scripts/scan-secrets.sh

note "unified gate (ci)"
run_profile ci no --check-timeout 1800

note "external-prerequisite profiles (passed or explicitly unverified)"
# Package is macOS-only. On macOS, a failed build or signature fails the verifier.
run_profile package yes --check-timeout 600
# Client verification requires an explicit opt-in and a pinned Claude Code CLI.
# Windows is the mirror image: its only check targets host_os=windows, so every
# other platform must report it as unverified rather than run it. "yes" means
# blocked counts as unverified; it never counts as a pass.
for p in client windows; do
  run_profile "$p" yes
done

printf '\n'
if [ "$fail" -eq 0 ]; then
  if [ "$blocked" -gt 0 ]; then
    printf 'ALL VERIFIED (available checks only; %s suites/profiles blocked / unverified)\n' "$blocked"
  else
    printf 'ALL VERIFIED\n'
  fi
else
  printf 'SOMETHING FAILED\n'
fi
exit "$fail"

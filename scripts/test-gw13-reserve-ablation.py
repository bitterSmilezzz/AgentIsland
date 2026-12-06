#!/usr/bin/env python3
"""Verify that the reservation tests detect admission based on recorded spend alone."""
from __future__ import annotations

import json
import shutil
import tempfile
from pathlib import Path

from automation.go_ablation import run_gateway_tests

ROOT = Path(__file__).resolve().parents[1]

MUTANT_OLD = (
    "\tif recorded >= budget || estimate > budget-recorded {\n"
    "\t\treturn Reservation{}, false\n"
    "\t}\n"
    "\tif held >= budget-recorded || estimate > budget-recorded-held {"
)
MUTANT_NEW = "\tif recorded >= budget {"

EXPECTED = {
    "TestTwoInFlightRequestsCannotBothCrossTheBudget":
        "the second claim must be refused, not admitted on the recorded spend alone",
    "TestRecordedAndInFlightAreAddedTogether":
        "recorded spend and held tokens must both count against a new claim",
}
RUN = "^(" + "|".join(EXPECTED) + ")$"


def main() -> int:
    _, issues = run_gateway_tests(ROOT / "go-core", RUN, dict.fromkeys(EXPECTED))
    if issues:
        print(json.dumps({"schema_version": 1, "baseline_issues": issues, "experiments": []}))
        return 1

    with tempfile.TemporaryDirectory(prefix="ablate-gw13-") as tmp:
        module = Path(tmp) / "go-core"
        shutil.copytree(ROOT / "go-core", module)
        path = module / "gateway" / "reserve.go"
        text = path.read_text(encoding="utf-8")
        if text.count(MUTANT_OLD) != 1:
            print(json.dumps({"schema_version": 1, "issues": ["mutation anchor must match once"]}))
            return 1
        path.write_text(text.replace(MUTANT_OLD, MUTANT_NEW, 1), encoding="utf-8")
        rc, issues = run_gateway_tests(module, RUN, EXPECTED)
    print(json.dumps({"schema_version": 1, "experiments": [{
        "id": "recorded_spend_only_fails_reservation_tests",
        "tests": list(EXPECTED), "ledger_removal_red": not issues,
        "mutant_returncode": rc, "issues": issues,
    }]}))
    return 0 if not issues else 1


if __name__ == "__main__":
    raise SystemExit(main())

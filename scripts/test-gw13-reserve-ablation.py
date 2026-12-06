#!/usr/bin/env python3
"""Ablation for gw13.reserve: prove the reservation ledger is what the cases test.

Two facts belong together, and this script reports both:

  - With the ledger in place the cases pass (the baseline).
  - With the ledger replaced by "consult the recorded spend only" -- the
    exact bug the reservation was introduced for -- the same cases FAIL,
    naming the reservation in their messages.

Some checks show they are not vacuous by removing a defence and watching the
suite stay green. This one is the opposite direction, and calling that
"false green: false" would read as "the check is empty" when the measurement
says the reverse. The payload therefore names the direction:
`ledger_removal_red` is the evidence, and it must be true.
"""
from __future__ import annotations

import json
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

# Both defence lines are replaced at once: either alone already refuses the
# ordinary case, so removing one of them is removing one of two locks, not
# the bug. A single-line ablation still passes, and that is expected.
MUTANT_OLD = (
    "\tif recorded >= budget || estimate > budget-recorded {\n"
    "\t\treturn Reservation{}, false\n"
    "\t}\n"
    "\tif held >= budget-recorded || estimate > budget-recorded-held {"
)
MUTANT_NEW = "\tif recorded >= budget {"

RUN = "^(TestTwoInFlightRequestsCannotBothCrossTheBudget|TestRecordedAndInFlightAreAddedTogether)$"


def run_tests(tree: Path) -> subprocess.CompletedProcess:
    return subprocess.run(
        ["go", "test", "-count=1", "-run", RUN, "./gateway/"],
        cwd=str(tree / "go-core"), capture_output=True, text=True, timeout=900,
    )


def emit(experiment: dict) -> None:
    print(json.dumps({"schema_version": 1, "experiments": [experiment]}, ensure_ascii=False))


def fail(reason: str) -> int:
    emit({"id": "ledger_removal_turns_the_cases_red", "ledger_removal_red": False,
          "reason": reason})
    return 1


def main() -> int:
    baseline = run_tests(ROOT)
    if baseline.returncode != 0:
        return fail("the cases do not pass on the unmodified tree")
    with tempfile.TemporaryDirectory(prefix="ablate-gw13-") as tmp:
        work = Path(tmp) / "go-core"
        shutil.copytree(ROOT / "go-core", work, ignore=shutil.ignore_patterns(".git"))
        path = work / "gateway" / "reserve.go"
        text = path.read_text()
        if MUTANT_OLD not in text:
            return fail("mutation anchor moved; the code changed shape")
        path.write_text(text.replace(MUTANT_OLD, MUTANT_NEW, 1))
        mutant = run_tests(Path(tmp))
    red = mutant.returncode != 0
    emit({
        "id": "ledger_removal_turns_the_cases_red",
        "baseline_passed": True,
        "mutant_returncode": mutant.returncode,
        "ledger_removal_red": red,
        "reason": "removing the reservation must make the cases fail; a green mutant would mean they test something else",
    })
    return 0 if red else 1


if __name__ == "__main__":
    sys.exit(main())
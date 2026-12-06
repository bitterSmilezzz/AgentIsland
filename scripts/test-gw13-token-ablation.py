#!/usr/bin/env python3
"""Ablation for gw13.token: prove the four-way limit is what the cases test.

Three independent defences are measured, each in its own copy of the tree:

  1. the budget comparison refuses at the allowance instead of past it;
  2. expiry is checked before the other three limits (operator ergonomics:
     an expired token must read as expired, not as model-denied);
  3. an undeclared budget is not the same as an exhausted one.

Each mutant must make the corresponding case fail. A green mutant means the
case does not actually test that defence. The payload names the direction
(`defence_removal_red`) rather than reusing `mutant_false_green`, whose
meaning in this repository is the opposite: a defence that is removed and
still leaves the suite green.
"""
from __future__ import annotations

import json
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

RUN = "^(TestTokenAllowsAndRefuses|TestUndeclaredBudgetIsNotZero|TestParseExpiryAcceptsOnlyStatedForms)$"

# Each experiment rewrites one defence in go-core/gateway/token.go.
EXPERIMENTS = [
    {
        "id": "budget_refuses_late_instead_of_at_the_allowance",
        "old": "\tif p.Budget != 0 && p.Used >= p.Budget {",
        "new": "\tif p.Budget != 0 && p.Used > p.Budget {",
        "reason": "a request that lands exactly on the allowance must be refused, not served",
    },
    {
        "id": "expiry_is_not_the_first_check",
        "old": ("\tif p.ExpiresAtMS != 0 && nowMS >= p.ExpiresAtMS {\n"
                "\t\treturn &TokenRefusal{Code: TokenExpired}\n"
                "\t}\n"
                "\tif p.Budget != 0 && p.Used >= p.Budget {"),
        "new": ("\tif p.Budget != 0 && p.Used >= p.Budget {\n"
                "\t\treturn &TokenRefusal{Code: TokenBudgetExceeded}\n"
                "\t}\n"
                "\tif p.ExpiresAtMS != 0 && nowMS >= p.ExpiresAtMS {"),
        "reason": "the operator fixes expiry first, so an expired token must report expiry",
    },
    {
        "id": "undeclared_budget_is_read_as_exhausted",
        "old": "\tif p.Budget != 0 && p.Used >= p.Budget {",
        "new": "\tif p.Used >= p.Budget {",
        "reason": "a zero budget means not declared, never already spent",
    },
]


def run_tests(tree: Path) -> subprocess.CompletedProcess:
    return subprocess.run(
        ["go", "test", "-count=1", "-run", RUN, "./gateway/"],
        cwd=str(tree / "go-core"), capture_output=True, text=True, timeout=900,
    )


def emit(experiments: list) -> None:
    print(json.dumps({"schema_version": 1, "experiments": experiments}, ensure_ascii=False))


def main() -> int:
    baseline = run_tests(ROOT)
    if baseline.returncode != 0:
        emit([{"id": "baseline", "defence_removal_red": False,
              "reason": "the cases do not pass on the unmodified tree"}])
        return 1
    records = []
    for spec in EXPERIMENTS:
        with tempfile.TemporaryDirectory(prefix="ablate-token-") as tmp:
            work = Path(tmp) / "go-core"
            shutil.copytree(ROOT / "go-core", work, ignore=shutil.ignore_patterns(".git"))
            path = work / "gateway" / "token.go"
            text = path.read_text()
            if spec["old"] not in text:
                records.append({"id": spec["id"], "defence_removal_red": False,
                                "reason": "mutation anchor moved; the code changed shape"})
                continue
            path.write_text(text.replace(spec["old"], spec["new"], 1))
            mutant = run_tests(Path(tmp))
        red = mutant.returncode != 0
        records.append({"id": spec["id"], "defence_removal_red": red,
                        "mutant_returncode": mutant.returncode,
                        "reason": spec["reason"]})
    emit(records)
    return 0 if all(r["defence_removal_red"] for r in records) else 1


if __name__ == "__main__":
    sys.exit(main())
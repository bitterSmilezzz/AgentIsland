#!/usr/bin/env python3
"""Verify that the token policy tests detect three budget and expiry regressions."""
from __future__ import annotations

import json
import shutil
import tempfile
from pathlib import Path

from automation.go_ablation import run_gateway_tests

ROOT = Path(__file__).resolve().parents[1]
RUN = "^(TestTokenAllowsAndRefuses|TestUndeclaredBudgetIsNotZero)$"

EXPIRY = (
    "\tif p.ExpiresAtMS != 0 && nowMS >= p.ExpiresAtMS {\n"
    "\t\treturn &TokenRefusal{Code: TokenExpired}\n"
    "\t}\n"
)
BUDGET = (
    "\tif p.Budget != 0 && p.Used >= p.Budget {\n"
    "\t\treturn &TokenRefusal{Code: TokenBudgetExceeded}\n"
    "\t}\n"
)
EXPERIMENTS = (
    (
        "budget_refuses_late_instead_of_at_the_allowance",
        BUDGET, BUDGET.replace(">=", ">"),
        "TestTokenAllowsAndRefuses/budget_reached",
        'want "token_budget_exceeded", got <nil>',
    ),
    (
        "expiry_is_not_the_first_check",
        EXPIRY + BUDGET, BUDGET + EXPIRY,
        "TestTokenAllowsAndRefuses/expired_and_budget_reached",
        'want "token_expired", got token_budget_exceeded',
    ),
    (
        "undeclared_budget_is_read_as_exhausted",
        BUDGET, BUDGET.replace("p.Budget != 0 && ", ""),
        "TestUndeclaredBudgetIsNotZero",
        "an undeclared budget must not refuse: token_budget_exceeded",
    ),
)


def main() -> int:
    baseline = {name: None for _, _, _, name, _ in EXPERIMENTS}
    _, issues = run_gateway_tests(ROOT / "go-core", RUN, baseline)
    if issues:
        print(json.dumps({"schema_version": 1, "baseline_issues": issues, "experiments": []}))
        return 1

    records = []
    for experiment, old, new, name, message in EXPERIMENTS:
        with tempfile.TemporaryDirectory(prefix="ablate-token-") as tmp:
            module = Path(tmp) / "go-core"
            shutil.copytree(ROOT / "go-core", module)
            path = module / "gateway" / "token.go"
            text = path.read_text(encoding="utf-8")
            if text.count(old) != 1:
                records.append({"id": experiment, "defence_removal_red": False,
                                "issues": ["mutation anchor must match once"]})
                continue
            path.write_text(text.replace(old, new, 1), encoding="utf-8")
            rc, issues = run_gateway_tests(module, RUN, {name: message})
        records.append({"id": experiment, "test": name, "defence_removal_red": not issues,
                        "mutant_returncode": rc, "issues": issues})
    print(json.dumps({"schema_version": 1, "experiments": records}))
    return 0 if all(record["defence_removal_red"] for record in records) else 1


if __name__ == "__main__":
    raise SystemExit(main())

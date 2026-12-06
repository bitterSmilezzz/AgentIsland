"""Match Go test results for the GW-13 ablation checks."""
from __future__ import annotations

import json
import re
import subprocess
from pathlib import Path


def run_gateway_tests(
    module: Path, pattern: str, expected: dict[str, str | None],
) -> tuple[int, list[str]]:
    """Return the exit code and evidence mismatches. None expects a passing case."""
    run = subprocess.run(
        ["go", "test", "-json", "-count=1", "-run", pattern, "./gateway/"],
        cwd=module, capture_output=True, text=True, encoding="utf-8", timeout=180,
    )
    want_failure = any(message is not None for message in expected.values())
    issues = []
    if run.returncode != int(want_failure):
        issues.append(f"unexpected Go exit: {run.returncode}")

    outcomes = {}
    output = {name: [] for name in expected}
    for line in run.stdout.splitlines():
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            issues.append("non-JSON Go test output")
            continue
        if not isinstance(event, dict) or not isinstance(event.get("Action"), str):
            issues.append("invalid Go test event")
            continue
        action = event["Action"]
        name = event.get("Test")
        if action == "build-fail" or event.get("FailedBuild"):
            issues.append("Go build failed")
        if name and action in ("pass", "fail", "skip"):
            outcomes[name] = action
        if name in output and action == "output":
            output[name].append(event["Output"].strip())

    for name, message in expected.items():
        wanted = "pass" if message is None else "fail"
        actual = outcomes.get(name, "missing")
        if actual != wanted:
            issues.append(f"{name}: expected {wanted}, got {actual}")
        elif message is not None:
            assertion = re.compile(r".+:\d+: " + re.escape(message))
            if not any(assertion.fullmatch(line) for line in output[name]):
                issues.append(f"{name}: missing expected assertion: {message}")
    return run.returncode, issues

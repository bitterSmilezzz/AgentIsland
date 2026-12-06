#!/usr/bin/env python3
"""Run the registered Windows plan hook check and verify each case ran."""
from __future__ import annotations

import json
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CHECK = "plan.windows-hook"


def declared_cases(check: dict) -> set[str]:
    """Require every Go test in the registered files, independent of -run."""
    pattern = re.compile(r"^func (Test\w+)\(", re.MULTILINE)
    return {name for path in check["test_files"]
            for name in pattern.findall((ROOT / path).read_text(encoding="utf-8"))
            if name != "TestMain"}


def main() -> int:
    registry = json.loads((ROOT / "scripts/automation/registry.json").read_text(encoding="utf-8"))
    check = registry["checks"][CHECK]
    cases = sorted(declared_cases(check))
    if not cases:
        print(f"{CHECK}: no declared Go tests", file=sys.stderr)
        return 1
    command = list(check["command"])
    command[command.index("-v")] = "-json"
    print(f"{CHECK}: {command}", flush=True)
    run = subprocess.run(command, cwd=ROOT, stdout=subprocess.PIPE,
                         encoding="utf-8", timeout=300)
    actions: dict[str, list[str]] = {name: [] for name in cases}
    malformed = False
    for line in run.stdout.splitlines():
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            print(f"{CHECK}: non-JSON Go test output", file=sys.stderr)
            malformed = True
            continue
        action, name = event["Action"], event.get("Test")
        if action == "output":
            sys.stdout.write(event["Output"])
        if name in actions and action in ("run", "pass", "fail", "skip"):
            actions[name].append(action)
    missing = [name for name in cases if actions[name] != ["run", "pass"]]
    if missing:
        print(f"{CHECK}: cases without a run and pass: {', '.join(missing)}", file=sys.stderr)
    return 1 if run.returncode or missing or malformed else 0


if __name__ == "__main__":
    raise SystemExit(main())

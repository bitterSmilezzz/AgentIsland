#!/usr/bin/env python3
"""Check that every go check's -run pattern actually selects at least one test.

Why this exists: a check registers a regex and a package. If the regex matches
nothing, `go test` exits 0 having run zero tests — the gate reports "passed"
while asserting nothing. That is the most expensive kind of green: it looks like
coverage and is silence.

The check uses `go test -list <run>` rather than running the tests, so it is
fast and side-effect free. A pattern that selects nothing fails here even when
the tests it was meant to cover exist and pass.

Only `go test` checks with a -run pattern and a package argument are inspected;
checks that run a whole package, or a script, or a binary, are out of scope.
"""
from __future__ import annotations

import json
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def go_checks(registry: dict) -> list[tuple[str, list[str], str, list[str]]]:
    out = []
    for cid, check in registry["checks"].items():
        command = check.get("command") or []
        if not command or command[0] != "go":
            continue
        if "-C" in command:
            at = command.index("-C")
            base, rest = command[1:at + 2], command[at + 2:]
        else:
            base, rest = [], command[1:]
        if not rest or rest[0] != "test":
            continue
        packages = [part for part in rest if part.startswith("./")]
        pattern = None
        for index, part in enumerate(rest):
            if part == "-run" and index + 1 < len(rest):
                pattern = rest[index + 1]
        if pattern is None or not packages:
            continue
        out.append((cid, base, pattern, packages))
    return out


def main() -> int:
    registry_path = ROOT / "scripts" / "automation" / "registry.json"
    if not registry_path.exists():
        print("检查无法执行：缺少 scripts/automation/registry.json")
        return 1
    registry = json.loads(registry_path.read_text(encoding="utf-8"))
    empty = []
    for cid, base, pattern, packages in go_checks(registry):
        args = ["go", *base, "test", "-list", pattern, *packages]
        try:
            result = subprocess.run(args, cwd=ROOT, capture_output=True, text=True, timeout=120)
        except subprocess.TimeoutExpired:
            empty.append((cid, "go test -list 超时"))
            continue
        names = [line.strip() for line in result.stdout.splitlines()
                 if line.strip().startswith(("Test", "Example", "Fuzz"))]
        if not names:
            empty.append((cid, pattern))
    if empty:
        print("以下检查项的 -run 模式选不到任何测试（门禁会假绿）：")
        for cid, pattern in empty:
            print(f"  - {cid}: {pattern}")
        print()
        print("这种绿是最贵的：它看起来像覆盖，实际什么都没断言。请修 -run 模式，或改用整包运行。")
        return 1
    print(f"检查项 -run 模式检查通过：{len(go_checks(registry))} 个 go 检查项都选得到测试")
    return 0


if __name__ == "__main__":
    sys.exit(main())

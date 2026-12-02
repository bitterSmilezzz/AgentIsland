#!/usr/bin/env python3
"""Report checks whose declared test_files do not cover what their -run selects.

Why this exists: a check's test_files is how a reader learns *where the evidence
lives*. When the -run pattern also selects tests in files that are not declared,
two things go wrong at once: the reader underestimates the evidence, and an
unrelated failing test turns this check red, pointing the reader at the wrong
fault.

This is a **report**, not a gate: fixing a wide pattern may mean narrowing the
regex (better) or declaring more files (also legitimate), and that choice needs
a human. The script prints both numbers so the choice is informed.
"""
from __future__ import annotations

import json
import os
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


def selected(cid: str, check: dict) -> tuple[list[str], list[str]] | None:
    command = check.get("command") or []
    declared = [t for t in (check.get("test_files") or []) if t.endswith(".go")]
    if not command or command[0] != "go" or not declared:
        return None
    if "-C" in command:
        at = command.index("-C")
        base, rest = command[at + 1], command[at + 2:]
    else:
        base, rest = None, command[1:]
    if not rest or rest[0] != "test":
        return None
    packages = [part for part in rest if part.startswith("./")]
    pattern = None
    for index, part in enumerate(rest):
        if part == "-run" and index + 1 < len(rest):
            pattern = rest[index + 1]
    if pattern is None or not packages:
        return None
    args = ["go"] + (["-C", base] if base else []) + ["test", "-list", pattern, *packages]
    try:
        result = subprocess.run(args, cwd=ROOT, capture_output=True, text=True, timeout=120)
    except subprocess.TimeoutExpired:
        return None
    tests = [line.strip() for line in result.stdout.splitlines()
             if line.strip().startswith("Test")]
    if not tests:
        return None
    bodies = ""
    for path in declared:
        candidate = ROOT / path
        if candidate.exists():
            bodies += candidate.read_text(encoding="utf-8", errors="replace")
    undeclared = [name for name in tests if ("func " + name) not in bodies]
    return tests, undeclared


def explained_overlap(check: dict) -> bool:
    """True when the check's own source already accounts for tests outside test_files.

    A test can legitimately back two contracts: `gw04.select` judges whether the
    selected candidate is right, `gw12.fallback` judges whether a failure switches
    to the next one, and both read the same file. Splitting the file to satisfy a
    one-file-one-check rule would cut real coverage, so the registry records the
    overlap in the check's source instead. This function is what keeps that
    decision from looking like an unexplained gap forever.
    """
    source = check.get("source") or []
    if isinstance(source, str):
        source = [source]
    return any("跨检查项重叠" in entry for entry in source)


def duplicate_owners(registry: dict) -> list[tuple[str, list[str]]]:
    """Files declared by more than one check, excluding legitimate variants.

    A check that carries command_env is a *variant* of the same driver: the
    registry already allows those to share a file. Anything else sharing a file
    means one failing test turns two checks red, and the reader cannot tell which
    contract broke.
    """
    owners: dict[str, list[str]] = {}
    for cid, check in registry["checks"].items():
        for path in (check.get("test_files") or []):
            owners.setdefault(path, []).append(cid)
    problems = []
    for path, ids in owners.items():
        if len(ids) < 2:
            continue
        plain = [cid for cid in ids
                 if not registry["checks"][cid].get("command_env")]
        if len(plain) > 1:
            problems.append((path, plain))
    return sorted(problems)


def main() -> int:
    registry_path = ROOT / "scripts" / "automation" / "registry.json"
    if not registry_path.exists():
        print("检查无法执行：缺少 scripts/automation/registry.json")
        return 1
    registry = json.loads(registry_path.read_text(encoding="utf-8"))

    duplicates = duplicate_owners(registry)
    if duplicates:
        print("同一测试文件被多个检查项声明（无 command_env 的重复）：")
        for path, ids in duplicates:
            print(f"  - {path}: {', '.join(ids)}")
        print()
        print("一个测试文件只该归一个检查项；否则它失败时两个检查项一起变红，读者分不清哪条契约坏了。")
        return 1

    rows = []
    for cid, check in registry["checks"].items():
        outcome = selected(cid, check)
        if outcome is None:
            continue
        tests, undeclared = outcome
        if undeclared and not explained_overlap(check):
            rows.append((cid, len(tests), len(undeclared), undeclared[:4]))
    if not rows:
        print("检查项 test_files 与实际选中的测试一致")
        return 0
    print("以下检查项的 -run 选中了未在 test_files 里声明的测试：")
    for cid, total, count, sample in sorted(rows, key=lambda row: -row[2]):
        print(f"  - {cid}: 选中 {total} 个，其中 {count} 个未声明（例：{'、'.join(sample)}）")
    print()
    print("两种修法都成立：收窄 -run 正则，或补全 test_files。选择取决于这些测试是否真属于本检查项——")
    print("若它们测的是别的事，正则太宽会把无关失败算到这个检查项头上。")
    return 0


if __name__ == "__main__":
    sys.exit(main())

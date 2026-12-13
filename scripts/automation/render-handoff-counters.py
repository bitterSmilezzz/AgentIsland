#!/usr/bin/env python3
"""Keep the HANDOFF three-minute table in step with the registry.

Why this exists: docs/需求状态.md has a generator, but docs/agent/HANDOFF.md -- the
first file a new agent reads -- kept its counts as hand-written prose. They drifted to
6/36/3 requirements, 314 checks and 308 ci checks while the registry said 7/35/3, 316
and 310. Nobody noticed because nothing checked it. These three rows are pure functions
of the registry, so they are generated here and compared by the gate.

The rest of the table stays human-written on purpose: "what changed recently" and
"which run passed" are facts about a moment, not about the registry.
"""
from __future__ import annotations

import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
REGISTRY = ROOT / "scripts/automation/registry.json"
HANDOFF = ROOT / "docs/agent/HANDOFF.md"
BEGIN = "<!-- generated:handoff-counters:begin -->"
END = "<!-- generated:handoff-counters:end -->"


def rows(registry: dict) -> str:
    statuses: dict[str, int] = {}
    for requirement in registry["requirements"].values():
        statuses[requirement["status"]] = statuses.get(requirement["status"], 0) + 1
    profiles = registry.get("profiles", {})
    bugs = registry.get("open_bugs", [])
    unresolved = [bug for bug in bugs if bug.get("status") not in ("closed", "resolved")]
    lines = [
        BEGIN,
        "| 需求 | {} 条，已完成 {}、部分完成 {}、未开始 {}。 |".format(
            len(registry["requirements"]),
            statuses.get("done", 0),
            statuses.get("partial", 0),
            statuses.get("planned", 0),
        ),
        "| 检查项 | {} 条。`fast` {}、`ci` {}。 |".format(
            len(registry["checks"]),
            len(profiles.get("fast", [])),
            len(profiles.get("ci", [])),
        ),
        "| 未修 bug | 共 {} 条登记，未修 {} 条：{}。 |".format(
            len(bugs),
            len(unresolved),
            "；".join(
                "{}（{}）".format(bug["id"], bug.get("short_reason") or bug["title"][:24] + "…")
                if len(bug["title"]) > 24 or bug.get("short_reason")
                else bug["id"]
                for bug in unresolved
            ),
        ),
        END,
    ]
    return "\n".join(lines)


def main() -> int:
    registry = json.loads(REGISTRY.read_text(encoding="utf-8"))
    expected = rows(registry)
    text = HANDOFF.read_text(encoding="utf-8")
    if "--write" in sys.argv:
        if BEGIN not in text or END not in text:
            print("markers missing; cannot rewrite", file=sys.stderr)
            return 1
        start = text.index(BEGIN)
        finish = text.index(END) + len(END)
        HANDOFF.write_text(text[:start] + expected + text[finish:], encoding="utf-8")
        print("handoff counters regenerated")
        return 0
    if BEGIN not in text or END not in text:
        print("HANDOFF 缺少生成块；跑 render-handoff-counters.py --write", file=sys.stderr)
        return 1
    current = text[text.index(BEGIN):text.index(END) + len(END)]
    if current != expected:
        print("HANDOFF 三分钟表与 registry 漂移；跑 render-handoff-counters.py --write", file=sys.stderr)
        return 1
    print("handoff counters match registry")
    return 0


if __name__ == "__main__":
    sys.exit(main())

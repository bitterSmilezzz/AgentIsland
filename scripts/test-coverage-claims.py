#!/usr/bin/env python3
"""Refuse a coverage note that names a check which does not exist."""
from __future__ import annotations

import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
NOTE = re.compile(r'由\s*([a-z][a-z0-9]*(?:[0-9][a-z0-9]*)?\.[a-z0-9][a-z0-9.\-]*)')


def audit(registry: dict) -> list[str]:
    ids = set(registry['checks'])
    problems = []
    for rid, requirement in registry['requirements'].items():
        note = requirement.get('coverage_note') or ''
        for match in NOTE.finditer(note):
            name = match.group(1).rstrip('.')
            if name in ids or re.fullmatch(r'[a-z0-9]+\.[a-z]+', name) is None:
                continue
            # A note may say a check *will* cover something; only the past/current
            # form claims coverage today. The word 覆盖 must appear after the name.
            tail = note[match.end():match.end() + 12]
            if '覆盖' not in tail:
                continue
            problems.append(
                f'{rid} 的覆盖说明写「由 {name} 覆盖」，但登记里没有这个检查项'
                '：要么改成实际 id，要么补登记'
            )
    return problems


def main() -> int:
    registry = json.loads((ROOT / 'scripts/automation/registry.json').read_text(encoding='utf-8'))
    problems = audit(registry)
    if problems:
        print('覆盖说明引用了不存在的检查项：')
        for problem in problems:
            print('  - ' + problem)
        print()
        print('这类误名会让读者以为某格已被门禁覆盖，而实际没有任何用例在执行它（BUG-050）。')
        return 1
    print(f'覆盖说明引用的检查项均存在：{len(registry["requirements"])} 条需求')
    return 0


if __name__ == '__main__':
    sys.exit(main())
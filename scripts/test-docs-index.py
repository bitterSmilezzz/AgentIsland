#!/usr/bin/env python3
"""Check that the document index lists every spec document, and links resolve.

Why this exists: `docs/README.md` is the map a new agent reads first. Two things
rot silently — a spec document that nobody indexed (so nobody finds it), and a
link that points at a file somebody renamed. Both look fine in a diff.

Scope is deliberately narrow: only `docs/spec/` must be fully indexed. `adr/`,
`code-review/`, `validation/` and `research/` are organised by number and date
and indexed as *categories*, so demanding a row for each would be noise — the
first version of this check reported 474 such rows, which would have trained
everyone to ignore it.

Exit 1 on a broken link or an unindexed spec document, 0 otherwise.
"""
from __future__ import annotations

import os
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
INDEX = ROOT / "docs" / "README.md"
MUST_INDEX = "spec"


def main() -> int:
    # A checker must fail with a sentence, not a traceback: a missing input is a
    # finding ("the file this gate guards is gone"), not an accident.
    for needed in (INDEX, ROOT / "docs" / MUST_INDEX):
        if not needed.exists():
            print(f"文档索引检查无法执行：缺少 {needed.relative_to(ROOT)}")
            return 1
    text = INDEX.read_text(encoding="utf-8")
    links = re.findall(r"\]\(([^)]+\.md)\)", text)
    problems: list[str] = []

    # 1) Every relative link must resolve from docs/.
    for link in links:
        target = (ROOT / "docs" / link)
        if not Path(os.path.normpath(target)).exists():
            problems.append(f"broken link: {link}")

    # 2) Every document under docs/spec/ must appear in the index.
    linked = {os.path.normpath(link) for link in links}
    spec_dir = ROOT / "docs" / MUST_INDEX
    for name in sorted(os.listdir(spec_dir)):
        if not name.endswith(".md"):
            continue
        rel = os.path.join(MUST_INDEX, name)
        if rel not in linked:
            problems.append(f"not indexed: {rel}")

    if problems:
        print("文档索引与实物不一致：")
        for problem in problems:
            print("  -", problem)
        print()
        print("请在 docs/README.md 里补上对应行，或修正失效链接。")
        return 1
    print("文档索引 与实物一致")
    return 0


if __name__ == "__main__":
    sys.exit(main())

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

    # 3) README's「当前限制」must stay a list of checkable claims.
    #
    # AGENTS.md 要求「已知限制条目必须逐条对着代码核实再留着——过期的限制比没有
    # 限制更误导人」。这条门禁不能替人核实语义，但它能挡住两种最常见的形式腐坏：
    # 整节被删掉（于是就没人知道还有哪些限制），以及某条限制不再指向任何代码锚点
    # （于是没人知道该去哪儿核）。带 ` 的标识符或 .md/.go/.sh/.mjs 路径都算锚点。
    readme = ROOT / "README.md"
    if not readme.is_file():
        problems.append("README.md is missing; its 当前限制 section cannot be checked")
    else:
        body = readme.read_text(encoding="utf-8")
        marker = "## 当前限制"
        if marker not in body:
            problems.append("README.md no longer has a 当前限制 section")
        else:
            section = body.split(marker, 1)[1]
            # The section ends at the next level-2 heading, if any.
            for line in section.splitlines():
                if line.startswith("## "):
                    section = section.split(line, 1)[0]
                    break
            entries = [line for line in section.splitlines() if line.startswith("- ")]
            if not entries:
                problems.append("README.md 的当前限制节没有任何条目")
            for entry in entries:
                # An anchor is an inline-code identifier or a path to a source/doc file.
                has_anchor = bool(re.search(r"`[^`]+`", entry)) or bool(
                    re.search(r"[\w./-]+\.(?:md|go|sh|mjs|py|json)", entry))
                if not has_anchor:
                    problems.append("README.md 的限制条目没有代码锚点，无法核对：" + entry[:60])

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

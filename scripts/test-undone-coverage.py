#!/usr/bin/env python3
"""Check that every open "待做" item is accounted for in the未做项论证 document.

Why this exists: `docs/spec/未做项论证.md` explains why each unfinished item is
still unfinished. It is human-written, so it can silently fall behind the
registry — and a document that claims to cover everything while missing an item
is worse than no document, because a reader stops looking.

This gate closes that hole mechanically: for every requirement whose
`coverage_note` is partial and names a 待做 (or 待验) list, each item in that
list must appear in the document. It does not check the *quality* of the
explanation — only that nothing is silently dropped. Prose quality stays a
reviewer's job; coverage does not have to be.

Two conventions the check relies on:

- items are separated by 、，or ；and listed after 待做/待验;
- a parenthetical gloss （...） is not part of the item's name.

Exit 1 on any uncovered item, 0 when everything is accounted for.
"""
from __future__ import annotations

import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REGISTRY = ROOT / "scripts" / "automation" / "registry.json"
DOC = ROOT / "docs" / "spec" / "未做项论证.md"

# 待做段落以这些词开头；一条 partial 说明里通常只有一段。
LEAD = re.compile(r"(?:待做|待验)[:：](.*)")
# Items are separated by 顿号 and semicolons. A comma appears *inside* an item's
# explanation ("……，是另一子系统"), so splitting on commas invents items that
# nobody named — the first version of this gate reported 18 such phantoms.
SPLIT = re.compile(r"、|；")
GLOSS = re.compile(r"（[^）]*）")
# A trailing explanation after a dash belongs to the item, not to its name.
DASH = re.compile(r"——.*$")


def open_items(note: str) -> list[str]:
    """Return the named items in a coverage note's 待做/待验 list."""
    match = LEAD.search(note)
    if not match:
        return []
    # The list ends at the first full stop: everything after it is a remark.
    body = match.group(1).split("。")[0]
    items = []
    for part in SPLIT.split(body):
        name = DASH.sub("", GLOSS.sub("", part)).strip().rstrip("。")
        if len(name) >= 4:
            items.append(name)
    return items



# A distinctive noun and a head verb are enough to recognise the same item in
# prose. Requiring the whole sentence would force the two documents to be
# word-for-word copies, which is not the point: the gate exists to catch a
# *silently dropped* item, not to police phrasing.
NOISE = re.compile(r"[的东西若将来真要用需先改那条契约当前无待接]")


def keywords(item: str) -> list[str]:
    """Split an item name into searchable fragments."""
    cleaned = GLOSS.sub("", DASH.sub("", item)).strip()
    # Keep the longest run of non-space text: that is the noun phrase.
    parts = [piece for piece in re.split(r"[\s/]+", cleaned) if len(piece) >= 2]
    return parts


def covered(item: str, document: str) -> bool:
    """An item counts as covered when any of its distinctive fragments appears.

    Chinese noun phrases put the head noun last ("黏性在 HTTP 面的可信会话身份"
    → 身份), and prose legitimately paraphrases the qualifiers. Requiring the
    whole phrase would force the two documents to be word-for-word copies, so
    the gate asks instead: does *some* fragment of this item's name appear?
    That still catches a silently dropped item, which is the real failure mode.
    """
    parts = keywords(item)
    if not parts:
        return True
    for part in parts:
        probe = part.strip()
        if len(probe) >= 3 and probe in document:
            return True
    # Fall back to the last two characters of the longest fragment: the head
    # noun is what prose is most likely to keep.
    key = max(parts, key=len)
    return len(key) >= 4 and key[-4:] in document



def requirement_rows(document: str) -> dict[str, list[str]]:
    """Map each requirement id to the table rows that name it.

    A row's first cell is either one id ("GW-11") or a set ("GW-07 / GW-16"),
    so every id named there shares that row's text.
    """
    rows: dict[str, list[str]] = {}
    for line in document.splitlines():
        if not line.startswith("|"):
            continue
        cells = [cell.strip() for cell in line.strip().strip("|").split("|")]
        if not cells:
            continue
        ids = [token for token in re.split(r"[\s/]+", cells[0]) if re.fullmatch(r"[A-Z]+-\d+", token)]
        for rid in ids:
            rows.setdefault(rid, []).append(line)
    return rows




def names_no_open_items(note: str) -> bool:
    """True when the note declares an empty 待做/待验 list.

    The list must literally start with 无 — that is the form this registry uses
    to say "every remaining scenario is a decided non-goal". A note with no
    marker at all is not this case; the plain item check covers it.
    """
    match = LEAD.search(note)
    if not match:
        return False
    return match.group(1).strip().startswith("无")


def in_undone_section(rid: str) -> bool:
    """True when this requirement has a row under the 不做 (decided) section.

    Section boundaries are the markdown headings: the table after the 不做
    heading runs until the next heading. A row anywhere else is not a decision,
    so it cannot license an empty 待做 list.
    """
    lines = DOC.read_text(encoding="utf-8").splitlines()
    inside = False
    for line in lines:
        if line.startswith("## "):
            inside = line.strip().startswith("## 不做")
            continue
        if not inside or not line.startswith("|"):
            continue
        cells = [cell.strip() for cell in line.strip().strip("|").split("|")]
        if not cells:
            continue
        ids = [token for token in re.split(r"[\s/]+", cells[0]) if re.fullmatch(r"[A-Z]+-\d+", token)]
        if rid in ids:
            return True
    return False
def main() -> int:
    # Same rule as the index check: a missing input is a finding, not a crash.
    for needed in (REGISTRY, DOC):
        if not needed.exists():
            print(f"未做项论证 覆盖检查无法执行：缺少 {needed.relative_to(ROOT)}")
            return 1
    registry = json.loads(REGISTRY.read_text(encoding="utf-8"))
    raw = DOC.read_text(encoding="utf-8")
    document = GLOSS.sub("", raw)
    rows = requirement_rows(raw)
    missing = []
    for rid, req in registry["requirements"].items():
        note = req.get("coverage_note") or ""
        if not note.startswith("partial"):
            continue
        # Search only inside this requirement's own rows. Searching the whole
        # document lets a word from a neighbouring row answer for an item that
        # was silently dropped here -- the first version of this gate passed a
        # negative test that deleted a row outright, which made it worthless.
        scope = " ".join(rows.get(rid, [])) or ""
        for item in open_items(note):
            if not covered(item, scope):
                missing.append(f"{rid}: {item}")
        # A note that says 待做：无 is a claim, not an absence: it asserts every
        # remaining scenario is a decided non-goal. That claim has to land in the
        # 不做 table, or it is the same silent drop this gate exists to stop --
        # "no contract yet" is a gap, and calling it "decided not to do" hides it.
        if names_no_open_items(note):
            if not in_undone_section(rid):
                missing.append(f"{rid}: 待做标为「无」，但未落到「不做：已定案」表")
    # Every data row must state an unblock condition.
    #
    # 这张表的每一行都在说「这件事还没做」。解封条件那一列回答的是「什么情况下会做」：
    # 它空着，就等于「永远不做」而仍占着「待做」的位置——读者会一直等一个不会来的
    # 交付。这一列也是唯一能让人复核「现在还成立吗」的锚点。
    #
    # 解析必须认得出分节行：表里用 `| **外部** |` 这类一行一格的写法分隔四类，
    # 把它们当数据行会误报 25 行（第一次写这个检查时就犯过）。这里要求至少 4 列、
    # 且第一列以 A-Z 前缀加数字的需求 id 开头。
    structural = []
    for line in raw.splitlines():
        if not line.startswith('|'):
            continue
        cells = [cell.strip() for cell in line.strip('|').split('|')]
        if len(cells) < 4:
            continue
        first = cells[0].strip('*').strip()
        token = first.split()[0] if first.split() else ''
        prefix, _, digits = token.partition('-')
        if not (prefix and prefix.isalpha() and prefix.isupper() and digits.isdigit()):
            continue
        if not cells[-1] or cells[-1] in ('—', '-'):
            structural.append(f'{first}: 缺解封条件（空着等于「永远不做」）')
    missing.extend(structural)

    if missing:
        print("未做项论证 未覆盖以下待做项：")
        for entry in missing:
            print("  -", entry)
        print()
        print("请把每条写进 docs/spec/未做项论证.md 的对应分类表（外部/取证/决策/不做），")
        print("并给出依据与解封条件；只写「待做」而不写为什么，等于没写。")
        return 1
    print("未做项论证 覆盖检查通过")
    return 0


if __name__ == "__main__":
    sys.exit(main())

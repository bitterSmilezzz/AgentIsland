import json, pathlib, re, sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
REGISTRY = ROOT / "scripts/automation/registry.json"
DOC = re.compile(r"docs/spec/checks/[a-z0-9][a-z0-9.\-]*\.md")


def main() -> int:
    """Check the "summary + pointer" shape used to keep the registry under its ceiling.

    Why this exists: a check's source used to be the only place its reasoning lived,
    so it grew until the registry itself hit a byte ceiling (BUG-119). Moving the long
    part into docs/spec/checks/<id>.md keeps the reasoning and shrinks the registry, but
    only if the pointer stays honest: the file must exist, must be the one named after
    this check, and the registry must still say something on its own.
    """
    registry = json.loads(REGISTRY.read_text(encoding="utf-8"))
    errors = []
    pointers = 0
    for cid, check in registry["checks"].items():
        source = check.get("source")
        text = source if isinstance(source, str) else "\n".join(source or [])
        named = DOC.findall(text)
        if not named:
            continue
        for path in named:
            pointers += 1
            target = ROOT / path
            if not target.is_file():
                errors.append(f"{cid}: 指向的文档不存在：{path}")
                continue
            # The document must be this check's own file, not a shared dumping ground.
            if target.stem != cid:
                errors.append(f"{cid}: 指向 {path}，但文件名应是 {cid}.md")
                continue
            # The summary has to stand alone: a pointer with nothing else is a stub.
            remaining = DOC.sub("", text).strip()
            if len(remaining) < 120:
                errors.append(f"{cid}: 摘要过短（{len(remaining)} 字符），指针不能代替判据本身")
            # And the document must actually carry the detail, not just repeat the summary.
            if target.stat().st_size < len(remaining) * 2:
                errors.append(f"{cid}: {path} 只有 {target.stat().st_size} 字节，不像承载了详解")
            # Some strings in a source are read by other gates, not by people, so a
            # move must keep them in the registry. 【跨检查项重叠】 is one: report-check-scope.py
            # greps for it to accept a file shared by two checks. Moving it into the
            # document made a legitimate overlap read as an unexplained gap -- caught
            # while migrating gw13.pricing, and the reason this rule exists.
            if "跨检查项重叠" in target.read_text(encoding="utf-8") and "跨检查项重叠" not in text:
                errors.append(f"{cid}: {path} 里有【跨检查项重叠】，但 registry 的摘要没保留这个标记"
                              f"（report-check-scope.py 靠它认这个豁免）")
    if errors:
        for error in errors:
            print(error, file=sys.stderr)
        return 1
    print(f"{pointers} 条检查项用「摘要 + 指针」形态，全部自洽")
    return 0


if __name__ == "__main__":
    sys.exit(main())

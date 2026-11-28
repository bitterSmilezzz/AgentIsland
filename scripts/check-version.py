#!/usr/bin/env python3
"""Validate the published version against the Go main line's version sources."""
import re
import sys
from pathlib import Path

root = Path(__file__).resolve().parent.parent
version = (root / "VERSION").read_text(encoding="utf-8").strip()
go_source = (root / "go-desktop/internal/version/version.go").read_text(encoding="utf-8")
values = {
    "VERSION": version,
    "Go 常量": re.search(r'const Version = "([^"\n]+)"', go_source).group(1),
    "CHANGELOG": re.search(r'^## \[([^]\n]+)\]', (root / "CHANGELOG.md").read_text(encoding="utf-8"), re.M).group(1),
    "README": re.search(r'本文档描述 \*\*v([0-9.]+)', (root / "README.md").read_text(encoding="utf-8")).group(1),
}
expected = sys.argv[1] if len(sys.argv) > 1 else version
if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", expected) or any(value != expected for value in values.values()):
    raise SystemExit(f"版本漂移：期望 {expected}，实际 {values}")
print(f"✓ Go 主线 / 文档版本一致：{expected}")

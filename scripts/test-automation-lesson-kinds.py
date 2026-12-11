#!/usr/bin/env python3
"""AUTO-02 的「lesson来源」：类别真的写进账本，并且幂等键仍然成立。

这一条不是模块级判据（那在 test-automation-lesson-kind.py），而是端到端：
经由 pipeline 真正使用的那条路径（add_lesson → make_entry → append_entry）
写一条带类别的复盘，读回来确认类别可判、同一 run 的两类不会互相吞掉、
旧的无类别条目仍读作未分类。

账本路径用环境变量重定向到临时文件，绝不碰仓库里那份真实账本。
"""

import importlib.util
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
AUTOMATION = REPO / "scripts" / "automation"


def load_pipeline_module(ledger: Path):
    """把 pipeline 作为模块加载，且把它的账本路径指向临时文件。"""
    os.environ["AUTOMATION_WORKSPACE"] = str(ledger.parent / "workspace")
    spec = importlib.util.spec_from_file_location("pipeline_under_test", AUTOMATION / "pipeline.py")
    module = importlib.util.module_from_spec(spec)
    sys.modules["pipeline_under_test"] = module
    assert spec.loader is not None
    spec.loader.exec_module(module)
    module.LESSON_LEDGER = ledger
    return module


class LessonKindEndToEndTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.ledger = Path(self.temp.name) / "lessons.jsonl"
        self.pipeline = load_pipeline_module(self.ledger)

    def tearDown(self):
        self.temp.cleanup()

    def entries(self):
        if not self.ledger.exists():
            return []
        return [json.loads(line) for line in self.ledger.read_text(encoding="utf-8").splitlines() if line.strip()]

    def test_a_classified_lesson_is_written_and_reads_back(self):
        import lesson_kind
        key = self.pipeline.add_lesson(rule="先做对照再改判据", why="返工", evidence="run-900", date="2026-12-11", kind="rework")
        self.assertTrue(key)
        rows = self.entries()
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["evidence"], "rework:run-900")
        self.assertEqual(lesson_kind.parse(rows[0]["evidence"]), ("rework", "run-900"))

    def test_two_kinds_for_one_run_are_two_entries_not_a_duplicate(self):
        # The ledger's idempotency key is (key, seen_date, evidence). If the class
        # were dropped, the second call would be a same-identity repeat and the
        # ledger would refuse it as a different content — losing the distinction the
        # requirement asks for.
        self.pipeline.add_lesson(rule="同一 run 的两类证据", why="", evidence="run-901", date="2026-12-11", kind="rework")
        self.pipeline.add_lesson(rule="同一 run 的两类证据", why="", evidence="run-901", date="2026-12-11", kind="regression")
        rows = self.entries()
        self.assertEqual(len(rows), 2)
        self.assertEqual({row["evidence"] for row in rows}, {"rework:run-901", "regression:run-901"})

    def test_the_same_class_and_run_is_still_idempotent(self):
        self.pipeline.add_lesson(rule="幂等仍按 (键, 日期, 证据)", why="", evidence="run-902", date="2026-12-11", kind="rework")
        self.pipeline.add_lesson(rule="幂等仍按 (键, 日期, 证据)", why="", evidence="run-902", date="2026-12-11", kind="rework")
        self.assertEqual(len(self.entries()), 1)

    def test_a_lesson_without_a_kind_stays_unclassified(self):
        # Backwards compatibility is a claim, not a hope: the old call shape must
        # still record, and its evidence must read as "not classified" rather than
        # as one of the three classes.
        import lesson_kind
        self.pipeline.add_lesson(rule="不传类别仍可记录", why="", evidence="run-903", date="2026-12-11")
        rows = self.entries()
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["evidence"], "run-903")
        self.assertFalse(lesson_kind.is_classified(rows[0]["evidence"]))

    def test_an_unknown_kind_never_reaches_the_ledger(self):
        with self.assertRaises(ValueError):
            self.pipeline.add_lesson(rule="未知类别", why="", evidence="run-904", date="2026-12-11", kind="other")


if __name__ == "__main__":
    unittest.main(verbosity=2)

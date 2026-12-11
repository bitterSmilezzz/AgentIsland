#!/usr/bin/env python3
"""lesson_kind 的判据（AUTO-02 的「lesson来源」）。"""

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent / "automation"))

import lesson_kind as kind  # noqa: E402


class LabelTests(unittest.TestCase):
    def test_each_kind_round_trips(self):
        for value in kind.EVIDENCE_KINDS:
            with self.subTest(kind=value):
                self.assertEqual(kind.parse(kind.label(value, "run-42")), (value, "run-42"))

    def test_a_free_text_kind_is_refused(self):
        # The whole point of the enum is that the set of values stays small and
        # known. Accepting anything here would make "classification" a second free
        # text field, and six months later nobody could say which values exist.
        for bogus in ("", "other", "Rework", "rework ", "回归"):
            with self.subTest(value=bogus):
                with self.assertRaises(ValueError):
                    kind.label(bogus, "run-1")

    def test_an_empty_reference_is_not_evidence(self):
        # "which run" is the only reason the field exists; an empty reference
        # would record a class with nothing behind it.
        with self.assertRaises(ValueError):
            kind.label("rework", "")
        with self.assertRaises(ValueError):
            kind.label("rework", "   ")

    def test_a_reference_with_the_separator_is_refused(self):
        # Otherwise "rework:a:b" would parse back as ("rework", "a:b") or as
        # ("rework", "a") depending on which side was chosen, and the same bytes
        # would mean two things.
        with self.assertRaises(ValueError):
            kind.label("rework", "run:1")


class ParseTests(unittest.TestCase):
    def test_unknown_text_stays_unclassified_instead_of_guessing(self):
        # Old entries (written before this existed) carry a bare run id. They must
        # read as "not classified", never as one of the kinds: folding unknown into
        # a default would make every historical lesson look like a rework.
        for value in ("run-42", "", "rework", ":run", "reworkx:run-1"):
            with self.subTest(value=value):
                parsed_kind, reference = kind.parse(value)
                self.assertEqual(parsed_kind, "")
                self.assertEqual(reference, value)

    def test_classified_values_are_detected(self):
        self.assertTrue(kind.is_classified("rework:run-42"))
        self.assertTrue(kind.is_classified("fake_verification:gh-123"))
        self.assertFalse(kind.is_classified("run-42"))

    def test_the_three_kinds_are_exactly_the_ones_the_requirement_names(self):
        # docs/spec/需求测试矩阵.md asks for 返工/回归/假验证; a fourth kind would
        # be a new requirement nobody wrote.
        self.assertEqual(set(kind.EVIDENCE_KINDS), {"rework", "regression", "fake_verification"})


class EntryIdentityTests(unittest.TestCase):
    def test_two_kinds_for_one_run_are_two_entries(self):
        # The ledger's idempotency key is (key, seen_date, evidence). Two classes
        # recorded against the same run must therefore produce two distinct
        # identities rather than one swallowing the other.
        rework = kind.label("rework", "run-7")
        regression = kind.label("regression", "run-7")
        self.assertNotEqual(rework, regression)
        self.assertNotEqual(
            ("k", "2026-12-11", rework),
            ("k", "2026-12-11", regression),
        )


if __name__ == "__main__":
    unittest.main(verbosity=2)

#!/usr/bin/env python3
"""Fast verifier regressions: real shell/common, isolated fake suite entry points.

Run: python3 scripts/test-framework-verifier.py
No Go build, actual gates, opt-in changes or shared-repository writes.
"""
from __future__ import annotations

from pathlib import Path
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import unittest

SCRIPTS = Path(__file__).resolve().parent
META = (
    "test-automation-runner", "test-test-registry",
    "test-automation-adapters", "test-automation-driver", "test-automation-trigger",
    "test-automation-lessons", "test-automation-lesson-kind", "test-automation-lesson-kinds",
    "test-automation-evidence", "test-automation-development",
    "test-framework-verifier", "test-automation-snapshot", "test-automation-candidate", "test-automation-publish",
    "test-automation-pause",
    "test-automation-break",
)
# The main line is Go (ADR 0046): the verifier runs the Go toolchain, not cargo.
STUB = r'''
tool=${0##*/}
root=${0%/bin/*}
case "$tool:${1:-}" in
  python*:-c|python*:--) exec "$REAL_PYTHON" "$@" ;;
esac
rc=0
case "$tool:${1:-}" in
  go:*) key=go; text='go: all packages pass' ;;
  bash:scripts/stage-go-ui.sh) key=stage-go-ui.sh; text='UI staged' ;;
  bash:scripts/test-scan-secrets.sh) key=test-scan-secrets.sh; text='0 失败' ;;
  bash:scripts/scan-secrets.sh) key=scan-secrets.sh; text='扫描通过' ;;
  python*:scripts/automation/pipeline.py)
    key=$3
    # ci/package/windows run unattended in CI; client and windows are opt-in and
    # report blocked off their own platform. Listing windows here keeps the fixture
    # honest: a profile nobody teaches the stub about looks like a stray run.
    case "$key" in
      ci|package) text='{"outcome":"passed"}' ;;
      windows) text='{"outcome":"blocked"}'; rc=3 ;;
      *) text='{"outcome":"blocked"}'; rc=3 ;;
    esac ;;
  python*:scripts/*.py)
    key=${1##*/}; key=${key%.py}; text=OK
    [ -f "$root/$1" ] || exit 2 ;;
  *) printf 'unexpected fixture entry\n' >&2; exit 2 ;;
esac
source "$root/config.sh"
printf '%s\t%s\t%s\n' "$key" "$tool" "$*" >> "$root/calls.log"
printf '%s\n' "$text"
exit "$rc"
'''


class FrameworkVerifierTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="framework-verifier-")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        scripts = self.root / "scripts"
        (scripts / "automation").mkdir(parents=True)
        for name in ("verify-framework.sh", "common.sh"):
            shutil.copy2(SCRIPTS / name, scripts / name)
        for name in META:
            (scripts / f"{name}.py").touch()
        # 生成器类脚本要**真的复制**，不能 touch 成空文件：verify-framework.sh
        # 会执行它们，空文件被 python 解释成语法错误（exit 2），
        # 于是每个夹具用例都挂在这一条上（实测 20 项里 5 项红）。
        # 空 touch 只适用于「只要文件存在、不需要被执行」的脚本。
        for name in ("automation/render-matrix.py", "automation/render-status.py"):
            target = scripts / name
            source = SCRIPTS / name
            if source.is_file():
                shutil.copy2(source, target)
        for name in ("automation/selftest.py", "automation/pipeline.py",
                     "test-scan-secrets.sh", "scan-secrets.sh"):
            (scripts / name).touch()
        self.config = {}
        # PATH is deliberately closed: no host Python or real Go can leak in.
        for tool in ("dirname", "tail", "sed", "rg", "head", "tr"):
            target = shutil.which(tool)
            if target:
                (self.bin / tool).symlink_to(target)
        for tool in ("go", "bash", "python3", "python3.15", "python3.14"):
            entry = self.bin / tool
            entry.write_text(f"#!/bin/bash\nREAL_PYTHON={shlex.quote(sys.executable)}\n" + STUB)
            entry.chmod(0o755)

    def run_verifier(self):
        config = ['case "$key" in']
        for key, (text, rc) in self.config.items():
            config.append(f"  {shlex.quote(key)}) text={shlex.quote(text)}; rc={rc} ;;")
        config.append("esac\n")
        (self.root / "config.sh").write_text("\n".join(config))
        log = self.root / "calls.log"
        log.unlink(missing_ok=True)
        env = {"PATH": str(self.bin), "HOME": str(self.root), "PYTHONDONTWRITEBYTECODE": "1"}
        result = subprocess.run(
            ["/bin/bash", str(self.root / "scripts/verify-framework.sh")],
            cwd=self.root.parent, env=env, text=True, capture_output=True, timeout=180,
        )
        self.output = result.stdout + result.stderr
        self.calls = []
        if log.exists():
            for line in log.read_text().splitlines():
                key, tool, args = line.split("\t", 2)
                self.calls.append({"key": key, "tool": tool, "args": args.split()})
        return result.returncode

    def assert_passes(self):
        self.assertEqual(self.run_verifier(), 0, self.output)
        self.assertIn("ALL VERIFIED", self.output)

    def assert_fails(self):
        self.assertNotEqual(self.run_verifier(), 0, self.output)
        self.assertNotIn("ALL VERIFIED", self.output)

    def test_every_automation_meta_suite_runs_in_the_full_verifier(self):
        # The verifier lists its suites by hand; a newly added suite that nobody
        # lists simply never runs, which reads as "everything passed".
        listed = (SCRIPTS / "verify-framework.sh").read_text(encoding="utf-8")
        suites = sorted(path.stem for path in SCRIPTS.glob("test-automation-*.py"))
        self.assertTrue(suites, "no automation meta suites found")
        for name in suites:
            with self.subTest(suite=name):
                self.assertIn(name, listed, f"verifier never runs {name}")
                self.assertIn(name, META, f"verifier stub does not know {name}")

    def test_the_verifier_runs_the_go_toolchain_not_cargo(self):
        # ADR 0046: Rust left the main line. A verifier that still shells out to
        # cargo would fail on a tree that has no Cargo.toml at all — and would
        # look like a broken gate rather than a removed implementation.
        listed = (SCRIPTS / "verify-framework.sh").read_text(encoding="utf-8")
        self.assertIn("go -C go-core test", listed)
        self.assertNotIn("cargo", listed)

    def test_blocked_profiles_are_accepted_but_identified_as_unverified(self):
        self.assert_passes()
        self.assertIn("unverified", self.output.lower())

    def test_client_profile_prerequisite_is_explicitly_blocked(self):
        self.config = {
            "client": [
                '{"outcome":"blocked"}', 3,
            ],
        }
        self.assert_passes()
        self.assertIn("UNVERIFIED: client prerequisites unavailable", self.output)
        # The reported count must match the UNVERIFIED lines actually printed, so
        # a profile silently dropped from the loop cannot be hidden by the
        # summary number. Deriving the expected count from the same script would
        # be self-certifying: deleting `windows` from the loop would move the
        # expectation with it and still pass (verified by mutation).
        printed = self.output.count("UNVERIFIED:")
        self.assertIn(f"{printed} suites/profiles blocked / unverified", self.output)
        # Fixed contract, read from the script but not derived from it: both
        # opt-in profiles must be invoked. `windows` is the mirror of `client` —
        # its only check targets host_os=windows, so every other platform must
        # report it unverified instead of running it.
        verifier = (SCRIPTS / "verify-framework.sh").read_text(encoding="utf-8")
        for profile in ("client", "windows"):
            self.assertRegex(verifier, rf"for p in [^;]*\b{profile}\b[^;]*;\s*do",
                             f"verifier must invoke the {profile} profile")
        self.assertIn("ALL VERIFIED (available checks only", self.output)

    def test_exit_three_from_an_ordinary_suite_still_fails(self):
        self.config = {"go": ["blocked-looking output", 3]}
        self.assert_fails()
        self.assertNotIn("UNVERIFIED: go", self.output)

    def test_success_text_cannot_mask_failed_command(self):
        for key, text in (
            ("go", "go: all packages pass"),
            ("stage-go-ui.sh", "UI staged"),
            ("package", '{"outcome":"passed"}'),
            ("test-scan-secrets.sh", "0 失败"),
            ("scan-secrets.sh", "扫描通过"),
            ("ci", '{"outcome": "passed"}'),
            ("test-automation-runner", "OK"),
            ("selftest", "OK"),
        ):
            with self.subTest(key=key):
                self.config = {key: [text, 1]}
                self.assert_fails()

    def test_failure_does_not_skip_remaining_suites(self):
        self.config = {"go": ["go: all packages pass", 1]}
        self.assert_fails()
        self.assertTrue(set(META).issubset({call["key"] for call in self.calls}))
        self.assertIn("client", {call["key"] for call in self.calls})

    def test_ci_requires_valid_passed_json_and_zero_exit(self):
        for text, rc in (("not json", 0), ('{"outcome":"blocked"}', 0),
                         ('{"outcome":"failed"}', 0), ('{"outcome":"blocked"}', 3),
                         ('{"outcome":"passed"}', 3),
                         ('log says {"outcome":"passed"}', 0)):
            with self.subTest(text=text, rc=rc):
                self.config = {"ci": [text, rc]}
                self.assert_fails()

    def test_compact_and_pretty_ci_json_are_accepted(self):
        for text in ('{"outcome":"passed"}', '{\n  "outcome": "passed"\n}'):
            with self.subTest(text=text):
                self.config = {"ci": [text, 0]}
                self.assert_passes()

    def test_blocked_requires_exit_three(self):
        for profile in ("client",):
            for rc in (0, 1, 2):
                with self.subTest(profile=profile, rc=rc):
                    self.config = {profile: ['{"outcome":"blocked"}', rc]}
                    self.assert_fails()

    def test_profiles_can_really_pass(self):
        self.config = {profile: ['{"outcome":"passed"}', 0] for profile in ("client",)}
        self.assert_passes()
        for call in self.calls:
            if call["key"] in ("ci", "package", "client"):
                expected = ["scripts/automation/pipeline.py", "--profile", call["key"]]
                if call["key"] == "ci":
                    expected += ["--check-timeout", "1800"]
                if call["key"] == "package":
                    expected += ["--check-timeout", "600"]
                self.assertEqual(call["args"], expected)

    def test_profile_failures_and_inconsistent_passes_are_rejected(self):
        for profile in ("client",):
            for text, rc in (('{"outcome":"failed"}', 1),
                             ('{"outcome":"passed"}', 3), ("not json", 3)):
                with self.subTest(profile=profile, text=text, rc=rc):
                    self.config = {profile: [text, rc]}
                    self.assert_fails()

    def test_development_suite_is_executed_and_failure_propagates(self):
        self.config = {"test-automation-development": ["OK", 1]}
        self.assert_fails()
        self.assertIn("test-automation-development", {call["key"] for call in self.calls})

    def test_python315_is_preferred_when_available(self):
        self.assert_passes()
        python_calls = [call for call in self.calls if call["tool"].startswith("python")]
        self.assertTrue(python_calls)
        self.assertTrue(all(call["tool"] == "python3.15" for call in python_calls))

    def test_python3_without_versioned_python_is_supported_everywhere(self):
        (self.bin / "python3.15").unlink()
        (self.bin / "python3.14").unlink()
        self.assert_passes()
        python_calls = [call for call in self.calls if call["tool"].startswith("python")]
        self.assertTrue(python_calls)
        self.assertTrue(all(call["tool"] == "python3" for call in python_calls))
        self.assertTrue(set(META).issubset({call["key"] for call in python_calls}))

    def test_unsupported_python_fails_before_running_suites(self):
        (self.bin / "python3.15").unlink()
        (self.bin / "python3.14").unlink()
        (self.bin / "python3").write_text("#!/bin/bash\nprintf '3.9\\n'\n")
        self.assert_fails()
        self.assertIn("3.11", self.output)
        self.assertEqual(self.calls, [])


if __name__ == "__main__":
    unittest.main()

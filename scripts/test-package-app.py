#!/usr/bin/env python3
"""Offline packaging-gate regressions: stub go/codesign, real plutil only.

Every failure mode below is a mutation proof: the gate must reject a wrong
version stamp, a failed build, a bad signature and a missing icon instead of
passing a broken bundle. No real compilation happens here.
"""
from __future__ import annotations

import os
from pathlib import Path
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
REPO = HERE.parent
SCRIPT = HERE / "package-app.sh"
VERSION = (REPO / "VERSION").read_text(encoding="utf-8").strip()

GO_STUB = """#!/bin/bash
if [ "$*" = "env GOHOSTARCH" ]; then
    echo arm64
    exit 0
fi
test -f "$2/internal/uiassets/assets/index.html" || exit 8
echo "$*" >> "$FAKE_GO_CALLS"
if [ "${FAKE_GO_RC:-0}" != "0" ]; then
    echo "stub build failure" >&2
    exit "$FAKE_GO_RC"
fi
out=""
prev=""
for a in "$@"; do
    if [ "$prev" = "-o" ]; then out="$a"; fi
    prev="$a"
done
cat > "$out" <<'BODY'
#!/bin/bash
if [ "${1:-}" = "--version" ]; then
    echo "agentisland ${FAKE_STAMPED_VERSION:-0.0.0} (${FAKE_BUILD_KIND:-packaged})"
    exit "${FAKE_BIN_RC:-0}"
fi
exit 0
BODY
chmod 0755 "$out"
exit 0
"""

SIGN_STUB = """#!/bin/bash
echo "$*" >> "$FAKE_CODESIGN_CALLS"
case "$1" in
    --force)  exit "${FAKE_SIGN_RC:-0}" ;;
    --verify) exit "${FAKE_VERIFY_RC:-0}" ;;
    # `-dv` prints the signature description. The packaging gate reads it to
    # tell an ad-hoc signature from a Developer ID one, so the stub has to
    # answer like the real tool: no output would read as "not ad-hoc".
    -dv)      echo "Signature=${FAKE_SIGNATURE:-adhoc}"; exit 0 ;;
    *)        exit 0 ;;
esac"""

UNAME_STUB = """#!/bin/bash
echo Linux
"""


class PackageAppTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="package-app-fixture-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.go_calls = self.root / "go-calls.txt"
        self.sign_calls = self.root / "codesign-calls.txt"
        self.write_stub("go", GO_STUB)
        self.write_stub("codesign", SIGN_STUB)
        base_path = os.environ.get("PATH", "/usr/bin:/bin")
        self.env = {**os.environ,
                    "PATH": str(self.bin) + os.pathsep + base_path,
                    "FAKE_GO_CALLS": str(self.go_calls),
                    "FAKE_CODESIGN_CALLS": str(self.sign_calls),
                    "FAKE_STAMPED_VERSION": VERSION,
                    "TMPDIR": str(self.root)}
        self.env.pop("AGENTISLAND_PACKAGE_ICON", None)

    def write_stub(self, name, body):
        path = self.bin / name
        path.write_text(body)
        path.chmod(0o755)

    def run_script(self, *args, script=SCRIPT, **extra):
        env = {**self.env, **extra}
        return subprocess.run(["bash", str(script), *args], env=env,
                              capture_output=True, text=True, timeout=30)

    def out_dir(self):
        directory = self.root / "out"
        directory.mkdir(exist_ok=True)
        return directory

    def test_check_mode_passes_and_records_expected_calls(self):
        result = self.run_script("--check")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        go_calls = self.go_calls.read_text()
        self.assertIn("-trimpath", go_calls)
        self.assertIn("-ldflags", go_calls)
        self.assertIn("-X main.packageVersion=" + VERSION, go_calls)
        self.assertIn("./cmd/agentisland", go_calls)
        sign_calls = self.sign_calls.read_text()
        self.assertIn("--force --sign -", sign_calls)
        self.assertIn("--verify --strict", sign_calls)
        self.assertEqual(list(self.root.glob("agentisland-package.*")), [])

    def test_a_signature_that_is_not_adhoc_is_rejected(self):
        """--verify --strict only proves a signature is valid, not which one.

        This build ships ad-hoc signed and un-notarized (README says so, and
        Developer ID is not configured). Handing the packaging script a real
        identity would change what Gatekeeper does on first launch while
        still passing --verify, so the difference has to be asserted.
        """
        result = self.run_script("--check", FAKE_SIGNATURE="Developer ID Application: Nobody")
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("签名类型错误", result.stderr)

    def test_the_adhoc_expectation_is_a_real_check_not_a_tautology(self):
        """The positive case above passes for the right reason only if the stub
        answers like codesign does. Without the -dv branch the stub prints
        nothing and the check fails on every run -- so this asserts the stub
        shape too, otherwise the two cases could agree on a broken reading."""
        result = self.run_script("--check")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("-dv", self.sign_calls.read_text())
    def test_bundle_layout_and_plist_content(self):
        out = self.out_dir()
        result = self.run_script("--out", str(out))
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        bundle = out / "AgentIsland.app"
        binary = bundle / "Contents/MacOS/agentisland"
        plist = bundle / "Contents/Info.plist"
        self.assertTrue(binary.is_file())
        self.assertTrue((bundle / "Contents/Resources/icon.icns").is_file())
        self.assertEqual((bundle / "Contents/PkgInfo").read_bytes(), b"APPL????")
        self.assertNotEqual(os.stat(binary).st_mode & 0o111, 0)
        def extract(key):
            return subprocess.run(["plutil", "-extract", key, "raw", str(plist)],
                                  capture_output=True, text=True, check=True).stdout.strip()
        self.assertEqual(extract("CFBundleShortVersionString"), VERSION)
        self.assertEqual(extract("CFBundleVersion"), VERSION)
        self.assertEqual(extract("CFBundleIdentifier"), "dev.agentisland.go")
        self.assertEqual(extract("CFBundleExecutable"), "agentisland")
        self.assertEqual(extract("CFBundleIconFile"), "icon.icns")
        self.assertEqual(extract("LSMinimumSystemVersion"), "13.0")

    def test_existing_bundle_is_preserved(self):
        out = self.out_dir()
        bundle = out / "AgentIsland.app"
        bundle.mkdir()
        marker = bundle / "previous"
        marker.write_text("preserve")
        result = self.run_script("--out", str(out))
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertEqual(marker.read_text(), "preserve")
        self.assertFalse(self.go_calls.exists())

    def test_equal_source_version_without_linker_stamp_is_rejected(self):
        result = self.run_script("--check", FAKE_BUILD_KIND="source")
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("版本戳", result.stderr)
        self.assertEqual(list(self.root.glob("agentisland-package.*")), [])

    def test_version_stamp_drift_is_rejected(self):
        result = self.run_script("--check", FAKE_STAMPED_VERSION="9.9.9")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("版本", result.stderr)

    def test_build_failure_is_rejected(self):
        result = self.run_script("--check", FAKE_GO_RC="7")
        self.assertEqual(result.returncode, 7)
        self.assertIn("stub build failure", result.stderr)

    def test_signature_and_verify_failures_are_rejected(self):
        signed = self.run_script("--check", FAKE_SIGN_RC="1")
        self.assertNotEqual(signed.returncode, 0)
        self.assertIn("签名", signed.stderr)
        verified = self.run_script("--check", FAKE_VERIFY_RC="1")
        self.assertNotEqual(verified.returncode, 0)
        self.assertIn("--verify", verified.stderr)

    def test_missing_icon_is_rejected(self):
        absent = self.root / "absent.icns"
        result = self.run_script("--check", AGENTISLAND_PACKAGE_ICON=str(absent))
        self.assertEqual(result.returncode, 1)
        self.assertIn("图标", result.stderr)

    def test_version_separators_must_be_periods(self):
        script = self.root / "scripts/package-app.sh"
        script.parent.mkdir()
        script.write_bytes(SCRIPT.read_bytes())
        (self.root / "VERSION").write_text("0x1x0\n")
        result = self.run_script("--check", script=script)
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("版本错误", result.stderr)
        self.assertFalse(self.go_calls.exists())

    def test_usage_errors_exit_two(self):
        self.assertEqual(self.run_script("--bogus").returncode, 2)
        self.assertEqual(self.run_script("--out").returncode, 2)

    def test_non_macos_host_is_rejected(self):
        self.write_stub("uname", UNAME_STUB)
        result = self.run_script("--check")
        self.assertEqual(result.returncode, 1)
        self.assertIn("macOS", result.stderr)


if __name__ == "__main__":
    unittest.main(verbosity=2)

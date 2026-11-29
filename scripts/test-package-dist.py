#!/usr/bin/env python3
"""Offline distribution-artifact regressions with a stubbed app build.

ditto, hdiutil and unzip run for real so the verification chain is the same
code the gate exercises; only the .app builder is a stub. Negative cases prove
the gate rejects a failed build, a missing bundle, an unsigned app, a bad
version, existing artifacts and a non-macOS host.
"""
from __future__ import annotations

import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
REPO = HERE.parent
SCRIPT = HERE / "package-dist.sh"
VERSION = (REPO / "VERSION").read_text(encoding="utf-8").strip()
ARCH = os.uname().machine

APP_STUB = """#!/bin/bash
echo "$*" >> "$FAKE_APP_CALLS"
if [ "${FAKE_APP_RC:-0}" != "0" ]; then
    echo "stub app failure" >&2
    exit "$FAKE_APP_RC"
fi
out=""
prev=""
for a in "$@"; do
    if [ "$prev" = "--out" ]; then out="$a"; fi
    prev="$a"
done
if [ "${FAKE_APP_SKIP:-0}" != "0" ]; then
    exit 0
fi
mkdir -p "$out/AgentIsland.app/Contents/MacOS"
printf '#!/bin/bash\necho agentisland\n' > "$out/AgentIsland.app/Contents/MacOS/agentisland"
chmod 0755 "$out/AgentIsland.app/Contents/MacOS/agentisland"
cat > "$out/AgentIsland.app/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleExecutable</key><string>agentisland</string>
    <key>CFBundleIdentifier</key><string>dev.agentisland.fixture</string>
    <key>CFBundlePackageType</key><string>APPL</string>
</dict>
</plist>
PLIST
codesign --force --sign - "$out/AgentIsland.app"
exit 0
"""

APP_STUB_UNSIGNED = APP_STUB.replace("codesign --force --sign - ", ": ")

UNAME_STUB = """#!/bin/bash
echo Linux
"""


class PackageDistTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="package-dist-fixture-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.app_calls = self.root / "app-calls.txt"
        self.app_stub = self.root / "fake-package-app.sh"
        self.app_stub.write_text(APP_STUB)
        self.app_stub.chmod(0o755)
        env = {**os.environ,
               "FAKE_APP_CALLS": str(self.app_calls),
               "AGENTISLAND_PACKAGE_APP": str(self.app_stub)}
        self.env = env

    def run_script(self, *args, script=SCRIPT, **extra):
        return subprocess.run(["bash", str(script), *args], env={**self.env, **extra},
                              capture_output=True, text=True, timeout=300)

    def out_dir(self):
        directory = self.root / "out"
        directory.mkdir(exist_ok=True)
        return directory

    def test_check_mode_passes_and_builds_the_app(self):
        result = self.run_script("--check")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("--out", self.app_calls.read_text())
        self.assertIn("校验通过", result.stdout)

    def test_artifacts_land_in_out_dir_with_versioned_names(self):
        out = self.out_dir()
        result = self.run_script("--out", str(out))
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        zip_path = out / f"AgentIsland-{VERSION}-{ARCH}.zip"
        dmg_path = out / f"AgentIsland-{VERSION}-{ARCH}.dmg"
        self.assertTrue((out / "AgentIsland.app").is_dir())
        self.assertTrue(zip_path.is_file())
        self.assertTrue(dmg_path.is_file())
        names = subprocess.check_output(["unzip", "-l", str(zip_path)], text=True)
        self.assertIn("AgentIsland.app/", names)
        fmt = subprocess.check_output(["hdiutil", "imageinfo", "-format", str(dmg_path)],
                                      text=True).strip()
        self.assertEqual(fmt, "UDZO")

    def test_app_build_failure_propagates(self):
        result = self.run_script("--check", FAKE_APP_RC="7")
        self.assertEqual(result.returncode, 7)
        self.assertIn("stub app failure", result.stderr)

    def test_missing_app_bundle_is_rejected(self):
        result = self.run_script("--check", FAKE_APP_SKIP="1")
        self.assertEqual(result.returncode, 1)
        self.assertIn("应用包未生成", result.stderr)

    def test_existing_artifacts_are_protected(self):
        out = self.out_dir()
        marker = out / f"AgentIsland-{VERSION}-{ARCH}.zip"
        marker.write_text("preserve")
        result = self.run_script("--out", str(out))
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("产物已存在", result.stderr)
        self.assertEqual(marker.read_text(), "preserve")
        self.assertFalse(self.app_calls.exists())

    def test_unsigned_app_is_rejected_after_zip_roundtrip(self):
        unsigned = self.root / "unsigned-app.sh"
        unsigned.write_text(APP_STUB_UNSIGNED)
        unsigned.chmod(0o755)
        result = self.run_script("--check", AGENTISLAND_PACKAGE_APP=str(unsigned))
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("签名损坏", result.stderr)

    def test_usage_errors_exit_two(self):
        self.assertEqual(self.run_script("--bogus").returncode, 2)
        self.assertEqual(self.run_script("--out").returncode, 2)

    def test_non_macos_host_is_rejected(self):
        bin_dir = self.root / "bin"
        bin_dir.mkdir()
        stub = bin_dir / "uname"
        stub.write_text(UNAME_STUB)
        stub.chmod(0o755)
        base_path = os.environ.get("PATH", "/usr/bin:/bin")
        self.env["PATH"] = str(bin_dir) + os.pathsep + base_path
        result = self.run_script("--check")
        self.assertEqual(result.returncode, 1)
        self.assertIn("macOS", result.stderr)

    def test_version_separators_must_be_periods(self):
        scripts = self.root / "scripts"
        scripts.mkdir()
        shutil.copy2(SCRIPT, scripts / "package-dist.sh")
        (self.root / "VERSION").write_text("0x1x0\n")
        result = self.run_script("--check", script=scripts / "package-dist.sh")
        self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
        self.assertIn("版本错误", result.stderr)


if __name__ == "__main__":
    unittest.main(verbosity=2)

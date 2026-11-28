#!/usr/bin/env python3
"""Offline adapter regressions: fake packages and a mock browser runner."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

SOURCE = Path(__file__).resolve().parent / 'automation'
NODE = shutil.which('node')
TEST = 'test-session-refresh-focus.mjs'


class Adapters(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='adapter-fixture-')
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.scripts = self.root / 'scripts'
        (self.scripts / 'automation').mkdir(parents=True)
        shutil.copy2(SOURCE / 'browser-check.mjs', self.scripts / 'automation' / 'browser-check.mjs')
        self.lock = {'packages': {'node_modules/playwright': {'version': '1.64.0'}}}
        (self.root / 'package-lock.json').write_text(json.dumps(self.lock))
        self.marker = self.root / 'runner.json'
        (self.scripts / TEST).write_text("""
import fs from 'node:fs';
fs.writeFileSync(process.env.RUN_MARKER, JSON.stringify({module: process.env.TEST_BROWSER_MODULE, chromium: process.env.TEST_CHROMIUM_PATH}));
process.exit(Number(process.env.RUN_RC || '0'));
""")
        self.env = {k: v for k, v in os.environ.items() if k not in (
            'TEST_BROWSER_MODULE', 'TEST_CHROMIUM_PATH', 'ALLOW_PRIVATE_TEST_DATA',
            'NODE_OPTIONS', 'NODE_PATH')}
        self.env.update(RUN_MARKER=str(self.marker), HOME=str(self.root))
        self.browser = self.root / 'chromium'
        self.browser.write_text('fake executable; never launched\n')
        self.browser.chmod(0o700)
        self.package = self.make_package(self.root / 'node_modules/playwright')

    def make_package(self, directory, version='1.64.0', name='playwright'):
        directory.mkdir(parents=True, exist_ok=True)
        (directory / 'package.json').write_text(json.dumps({'name': name, 'version': version, 'type': 'module'}))
        (directory / 'index.mjs').write_text("""
import fs from 'node:fs';
if (process.env.IMPORT_MARKER) fs.writeFileSync(process.env.IMPORT_MARKER, 'imported');
export const chromium = { executablePath() { return %s; } };
""" % json.dumps(str(self.browser)))
        return directory / 'index.mjs'

    def browser_run(self, rc=0, args=None, **env):
        result = subprocess.run([NODE, str(self.scripts / 'automation/browser-check.mjs'),
                                 *(args if args is not None else [TEST])],
                                env={**self.env, **env}, capture_output=True, text=True, timeout=120)
        self.assertEqual(result.returncode, rc, result.stdout + result.stderr)
        self.assertNotIn('Traceback', result.stderr)
        return result

    def test_browser_default_success(self):
        self.browser_run()
        self.assertTrue(self.marker.exists())

    def test_browser_external_override_without_local_package(self):
        external = self.make_package(self.root / 'external playwright')
        shutil.rmtree(self.root / 'node_modules')
        self.browser_run(TEST_BROWSER_MODULE=str(external))
        self.assertTrue(self.marker.exists())

    def test_browser_override_mismatch_before_import(self):
        external = self.make_package(self.root / 'external', version='0.0.1')
        imported = self.root / 'imported'
        self.browser_run(3, TEST_BROWSER_MODULE=str(external), IMPORT_MARKER=str(imported))
        self.assertFalse(imported.exists())
        self.assertFalse(self.marker.exists())

    def test_browser_default_mismatch_before_import(self):
        self.make_package(self.package.parent, version='0.0.1')
        imported = self.root / 'imported'
        self.browser_run(3, IMPORT_MARKER=str(imported))
        self.assertFalse(imported.exists())
        self.assertFalse(self.marker.exists())

    def test_browser_wrong_name(self):
        self.make_package(self.package.parent, name='unrelated')
        self.browser_run(3)
        self.assertFalse(self.marker.exists())

    def test_browser_missing_chromium(self):
        self.browser.unlink()
        self.browser_run(3)
        self.assertFalse(self.marker.exists())

    def test_browser_unexecutable_chromium(self):
        self.browser.chmod(0o600)
        self.browser_run(3)
        self.assertFalse(self.marker.exists())

    def test_browser_chromium_override_reports_exception(self):
        override = self.root / 'external-chromium'
        override.write_text('never executed')
        override.chmod(0o700)
        self.browser.unlink()
        result = self.browser_run(TEST_CHROMIUM_PATH=str(override))
        self.assertIn('not version-pinned', result.stderr)
        self.assertEqual(json.loads(self.marker.read_text())['chromium'], str(override.resolve()))

    def test_browser_missing_chromium_override(self):
        self.browser_run(3, TEST_CHROMIUM_PATH=str(self.root / 'absent'))
        self.assertFalse(self.marker.exists())

    def test_browser_malformed_package(self):
        (self.package.parent / 'package.json').write_text('{')
        self.browser_run(3)
        self.assertFalse(self.marker.exists())

    def test_browser_missing_lock(self):
        (self.root / 'package-lock.json').unlink()
        self.browser_run(3)

    def test_browser_invalid_module_import(self):
        self.package.write_text('throw new Error("fixture import error");')
        self.browser_run(3)
        self.assertFalse(self.marker.exists())

    def test_browser_symlink_uses_target_package(self):
        external = self.make_package(self.root / 'external', version='0.0.1')
        self.package.unlink()
        self.package.symlink_to(external)
        self.browser_run(3)
        self.assertFalse(self.marker.exists())

    def test_browser_valid_directory_symlink(self):
        external = self.make_package(self.root / 'external')
        shutil.rmtree(self.package.parent)
        self.package.parent.symlink_to(external.parent, target_is_directory=True)
        self.browser_run()

    def test_browser_metadata_symlink_rejected(self):
        metadata = self.package.parent / 'package.json'
        moved = self.root / 'elsewhere.json'
        metadata.rename(moved)
        metadata.symlink_to(moved)
        self.browser_run(3)

    def test_browser_usage(self):
        self.browser_run(2, args=['unregistered.mjs'])
        self.browser_run(2, TEST_BROWSER_MODULE='relative/index.mjs')

    def test_browser_runner_failure(self):
        self.browser_run(1, RUN_RC='7')
        self.assertTrue(self.marker.exists())


if __name__ == '__main__':
    if not NODE:
        sys.exit('node is required for these offline fixture tests')
    unittest.main(verbosity=2)

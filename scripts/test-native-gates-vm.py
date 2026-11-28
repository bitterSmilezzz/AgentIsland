#!/usr/bin/env python3
"""Regression tests for isolation gates; never start a VM or native window."""
import importlib.util
import json
import shlex
import subprocess
import unittest
from pathlib import Path
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('native_vm', Path(__file__).with_name('native-gates-vm.py'))
vm = importlib.util.module_from_spec(spec)
spec.loader.exec_module(vm)


class IsolationTests(unittest.TestCase):
    def test_requires_exact_running_local_vm(self):
        row = dict(Name='test-vm', Source='local', Running=True, State='running')
        self.assertTrue(vm.vm_running([row], 'test-vm'))
        for changes in [dict(Name='other'), dict(Source='remote'), dict(Running=False),
                        dict(Running='true'), dict(State='stopped')]:
            self.assertFalse(vm.vm_running([dict(row, **changes)], 'test-vm'))
        self.assertFalse(vm.vm_running([], 'test-vm'))

    def test_rejects_host_public_and_unspecified_addresses(self):
        for address in ['127.0.0.1', '::1', '0.0.0.0', '::', '8.8.8.8', 'invalid']:
            with self.subTest(address=address), self.assertRaises(ValueError):
                vm.private_address(address)
        self.assertEqual(vm.private_address('192.168.64.3'), '192.168.64.3')

    def test_virtualized_logged_in_aqua_required(self):
        meta = dict(platform='Darwin', virtualized='1', console_uid=501, uid=501, python_ready=True, console_unlocked=True)
        self.assertTrue(vm.guest_verified(meta))
        for change in [dict(platform='Linux'), dict(virtualized='0'), dict(console_uid=0),
                       dict(console_uid='501'), dict(uid=502), dict(python_ready=False), dict(console_unlocked=False), dict(console_unlocked=None)]:
            self.assertFalse(vm.guest_verified(dict(meta, **change)))
        self.assertFalse(vm.guest_verified({}))

    def test_build_mismatch_reports_both_sides_and_the_fix(self):
        # 判据不放宽：不同 build 必须拒。
        with self.assertRaises(ValueError) as caught:
            vm.require_matching_builds('26A434', '27.0.1', '26B131', '27.2.1')
        message = str(caught.exception)
        self.assertIn('26A434', message, '必须报出来宾 build，否则排障还得自己去查')
        self.assertIn('26B131', message, '必须报出宿主 build')
        self.assertIn('27.0.1', message)
        self.assertIn('27.2.1', message)
        self.assertIn('软件更新', message, '必须给出可执行的修复动作')
        # 相同 build 放行。
        self.assertIsNone(vm.require_matching_builds('26B131', '27.2.1', '26B131', '27.2.1'))
        # 未知一侧时仍要拒绝，并且不因缺字段而崩掉。
        with self.assertRaises(ValueError) as caught:
            vm.require_matching_builds(None, None, '26B131', '27.2.1')
        self.assertIn('未知', str(caught.exception))
    @patch.object(vm.subprocess, 'run')
    def test_arp_fallback_after_missing_dhcp(self, run):
        run.side_effect = [subprocess.CompletedProcess([], 1, stdout=''),
                           subprocess.CompletedProcess([], 0, stdout='192.168.64.3\n')]
        self.assertEqual(vm.resolve_address('test-vm'), '192.168.64.3')
        self.assertEqual([call.args[0][4] for call in run.call_args_list], ['dhcp', 'arp'])

    @patch.object(vm.subprocess, 'run')
    def test_no_address_fails_closed(self, run):
        run.return_value = subprocess.CompletedProcess([], 1, stdout='')
        with self.assertRaisesRegex(ValueError, 'no address'):
            vm.resolve_address('test-vm')

    @patch.object(vm.subprocess, 'run')
    def test_resolver_cannot_target_host(self, run):
        run.return_value = subprocess.CompletedProcess([], 0, stdout='127.0.0.1')
        with self.assertRaises(ValueError):
            vm.resolve_address('test-vm')
        self.assertEqual(run.call_count, 1)


class PriorAcceptanceTests(unittest.TestCase):
    def test_only_verified_native_receipt_for_same_vm_authorizes_cleanup(self):
        import json, tempfile
        name = 'acceptance-' + 'a' * 32
        with tempfile.TemporaryDirectory() as directory:
            base = Path(directory)
            path = base / name
            path.mkdir()
            manifest = {'dist/AgentIsland.app/Contents/MacOS/agentisland': 'b' * 64}
            receipt = dict(passed=True, exit_code=0, vm='fixture-vm', guest_verified=True,
                           console_unlocked=True, manifest=manifest,
                           gates=['ui', 'dock', 'single-instance', 'cli-native', 'window-lifetime'])
            (path / 'manifest.json').write_text(json.dumps(manifest))
            (path / 'receipt.json').write_text(json.dumps(receipt))
            self.assertEqual(vm.verified_prior_acceptance(name, 'fixture-vm', base), 'b' * 64)
            credential_anchor_receipt = dict(
                receipt,
                gates=['ui', 'dock', 'single-instance', 'cli-native', 'window-lifetime', 'credential-anchor'])
            (path / 'receipt.json').write_text(json.dumps(credential_anchor_receipt))
            self.assertEqual(vm.verified_prior_acceptance(name, 'fixture-vm', base), 'b' * 64)
            for change in [dict(passed=False), dict(exit_code=True), dict(vm='other'),
                           dict(console_unlocked=False), dict(gates=['resource-soak']),
                           dict(gates=['credential-anchor', 'ui', 'dock', 'single-instance', 'cli-native', 'window-lifetime']),
                           dict(manifest={})]:
                (path / 'receipt.json').write_text(json.dumps(dict(receipt, **change)))
                with self.subTest(change=change), self.assertRaises(ValueError):
                    vm.verified_prior_acceptance(name, 'fixture-vm', base)
            with self.assertRaises(ValueError): vm.verified_prior_acceptance('../escape', 'fixture-vm', base)


class GuestCommandTests(unittest.TestCase):
    def test_credential_probe_command_launches_inside_aqua_session(self):
        run_id = '43db7d51aa6546578e34a12ed353024f'
        command = json.loads(vm.policy_anchor_command_literal(run_id))
        self.assertEqual(command, [
            '/usr/bin/open', '-n', '.build/NativePolicyAnchorProbe.app', '--args', run_id,
        ])

    def test_credential_probe_command_rejects_nonrandom_identity_shape(self):
        for run_id in ['', 'g' * 32, 'a' * 31, "a' + __import__('os').system('false')"]:
            with self.subTest(run_id=run_id), self.assertRaises(ValueError):
                vm.policy_anchor_command_literal(run_id)


class ResourceGateTests(unittest.TestCase):
    def evidence(self):
        import hashlib, json
        result_spec = importlib.util.spec_from_file_location('fixtures', Path(__file__).with_name('test-memory-soak-result.py'))
        fixtures = importlib.util.module_from_spec(result_spec)
        result_spec.loader.exec_module(fixtures)
        rows, receipt = fixtures.fixture()
        receipt.update(run_id='run-1', cleanup=dict.fromkeys(fixtures.result.CLEANUP_FIELDS, True))
        analysis = fixtures.result.analyze(rows, receipt, require_cleanup=True)
        manifest = {'scripts/' + name: 'digest' for name in ('resource-soak.py', 'memory-soak.py', 'measure-memory.py', 'analyze-memory-soak.py')}
        manifest['dist/AgentIsland.app/Contents/MacOS/agentisland'] = 'binary'
        values = dict.fromkeys(('baseline.json', 'running.json', 'environment.jsonl'), '{}')
        values['target.json'] = json.dumps(dict(pid=10, start=123))
        values.update({'manifest.json': json.dumps({'files': {name.removeprefix('scripts/'): value for name, value in manifest.items() if name.startswith('scripts/')}, 'binary_sha256': 'binary', 'run_id': 'run-1'}),
                       'samples.jsonl': '\n'.join(json.dumps(row) for row in rows),
                       'receipt.json': json.dumps(receipt), 'analysis.json': json.dumps(analysis)})
        data = {'files': {name: {'body': value, 'sha256': hashlib.sha256(value.encode()).hexdigest()} for name, value in values.items()},
                'postcheck': dict.fromkeys(('runner_absent','awake_absent','target_absent','lock_absent','baseline_unchanged'), True)}
        return data, manifest

    def check(self, data, manifest, exit_code=0):
        import json, tempfile
        with tempfile.TemporaryDirectory(dir=vm.SCRATCH) as directory:
            root = Path(directory)
            with patch.object(vm.subprocess, 'run', return_value=subprocess.CompletedProcess([], exit_code)), \
                    patch.object(vm, 'run', return_value=subprocess.CompletedProcess([], 0, stdout=json.dumps(data))):
                vm.run_resource(['ssh'], 'python', 'guest', root, manifest)
            return json.loads((root / 'receipt.json').read_text())

    def test_guest_reset_only_touches_this_tool_acceptance_instances(self):
        """BUG-007：复位只能杀本工具自己的验收实例，且必须复核消失。

        这里不启动任何 VM：把 ssh 换成记录器，直接在**本机**跑同一段脚本，
        用两个合成进程（一个带 acceptance 前缀、一个不带）证明判据是路径前缀而不是进程名。
        """
        import os
        import sys
        import tempfile
        import time
        with tempfile.TemporaryDirectory(prefix='guest-reset-') as temporary:
            home = Path(temporary).resolve()
            acceptance = home / 'agentisland-native-acceptance-deadbeef'
            (acceptance / 'dist/AgentIsland.app/Contents/MacOS').mkdir(parents=True)
            target = acceptance / 'dist/AgentIsland.app/Contents/MacOS/agentisland'
            # 不用 exec：exec 会把 shell 替换掉，ps 里只剩 sleep，夹具就不像真实 app 了。
            target.write_text('#!/bin/sh\nsleep 5\n')
            target.chmod(0o755)
            unrelated_dir = home / 'unrelated'
            unrelated_dir.mkdir()
            unrelated = unrelated_dir / 'agentisland'
            unrelated.write_text('#!/bin/sh\nsleep 5\n')
            unrelated.chmod(0o755)
            stale = subprocess.Popen([str(target)])
            keep = subprocess.Popen([str(unrelated)])
            self.addCleanup(lambda: [p.kill() for p in (stale, keep) if p.poll() is None])
            time.sleep(0.3)
            evidence = home / 'evidence'
            evidence.mkdir()
            calls = []

            real_run = subprocess.run

            def fake_ssh(argv, **options):
                calls.append(argv)
                # ssh 前缀换成 shell 执行：这段脚本本来就是给 `sh -c` 用的命令串。
                # `argv[-1]` 已是「解释器路径 + 引号包裹的代码」拼成的命令串，
                # 再交给 `sh -c` 会**二次解析**：解释器路径含空格时
                # （本机 python 位于 `.../Application Support/...`）会被切成两截，
                # 于是夹具恒红而真实 VM 路径（来宾 python 不含空格）不受影响。
                # `shlex.split` 按 shell 词法拆成 argv，与真实调用一样**不二次解析**。
                return real_run(shlex.split(argv[-1]), **options)

            with patch.object(vm.subprocess, 'run', side_effect=fake_ssh):
                # 与真实调用一致：解释器路径先经 `shlex.quote` 转义再传入。
                vm.reset_guest_acceptance(
                    ['ssh'], shlex.quote(sys.executable), str(home), evidence)
            record = __import__('json').loads((evidence / 'guest-reset.log').read_text())
            self.assertEqual(record['stopped'], 1)
            self.assertEqual(record['remaining'], 0)
            self.assertEqual(record['not_removed'], 0)
            # 迟滞的 LaunchServices 注册同样是故障源：旧解包目录必须被注销并删除。
            self.assertEqual(record['removed'], 1)
            self.assertFalse(acceptance.exists(), '旧验收目录必须被清掉')
            self.assertIsNotNone(stale.poll(), '验收实例必须被终止')
            self.assertIsNone(keep.poll(), '非验收实例（用户自己的 app）不得被终止')

    def test_guest_reset_refuses_when_an_instance_survives(self):
        """复核失败必须拒绝继续，而不是「以为清理了」。"""
        import sys
        import tempfile
        with tempfile.TemporaryDirectory(prefix='guest-reset-fail-') as temporary:
            home = Path(temporary).resolve()
            evidence = home / 'evidence'
            evidence.mkdir()

            def fake_ssh(argv, **options):
                class Result:
                    returncode = 0
                (evidence / 'guest-reset.log').write_text('{"stopped": 1, "remaining": 1}')
                return Result()

            with patch.object(vm.subprocess, 'run', side_effect=fake_ssh), \
                    self.assertRaises(ValueError):
                vm.reset_guest_acceptance(['ssh'], sys.executable, str(home), evidence)

    def test_scratch_directory_exists_on_a_clean_checkout(self):
        # `.build/` is git-ignored, so it is absent from a fresh checkout. The gate
        # stages temporary payloads there, so it must create the directory rather than
        # let TemporaryDirectory fail with FileNotFoundError. Exercise this against a
        # disposable checkout: removing the real `.build/` would erase user evidence.
        import sys
        import tempfile
        with tempfile.TemporaryDirectory(prefix='native-gates-clean-checkout-') as temporary:
            checkout = Path(temporary)
            scripts = checkout / 'scripts'
            scripts.mkdir()
            isolated_source = scripts / 'native-gates-vm.py'
            isolated_source.write_bytes(Path(vm.__file__).read_bytes())
            isolated_scratch = checkout / '.build'
            self.assertFalse(isolated_scratch.exists())
            spec = importlib.util.spec_from_file_location('native_gates_vm_clean_checkout', isolated_source)
            reloaded = importlib.util.module_from_spec(spec)
            sys.modules[spec.name] = reloaded
            try:
                spec.loader.exec_module(reloaded)
            finally:
                sys.modules.pop(spec.name, None)
            self.assertTrue(reloaded.SCRATCH.is_dir())
            self.assertEqual(reloaded.SCRATCH.resolve(), isolated_scratch.resolve())

    def test_preflight_hint_ignores_arbitrary_remote_details(self):
        import json, tempfile
        with tempfile.TemporaryDirectory() as directory:
            log = Path(directory) / 'gates.log'
            record = dict(stage='preflight', error_code='EXISTING_APPLICATION',
                          protocol_complete=False, budget_assessed=False,
                          exception='private-environment-must-not-appear')
            log.write_text('private-environment-must-not-appear\n' + json.dumps(record))
            hint = vm.resource_failure_hint(log)
            self.assertIn('[EXISTING_APPLICATION]', hint)
            self.assertNotIn('private-environment', hint)
            for invalid in ('private-environment-must-not-appear', [], {}):
                record['error_code'] = invalid
                log.write_text(json.dumps(record))
                self.assertEqual(vm.resource_failure_hint(log), 'Resource gate failed; evidence retained')

    def test_capture_failure_preserves_preflight_diagnostic(self):
        import json, tempfile
        with tempfile.TemporaryDirectory(dir=vm.SCRATCH) as directory:
            root = Path(directory)
            def failed_run(*args, **kwargs):
                kwargs['stdout'].write(json.dumps(dict(stage='preflight', error_code='LEASE_EXISTS',
                    protocol_complete=False, budget_assessed=False)))
                return subprocess.CompletedProcess([], 2)
            with patch.object(vm.subprocess, 'run', side_effect=failed_run), \
                    patch.object(vm, 'run', side_effect=subprocess.CalledProcessError(255, ['ssh'])):
                with self.assertRaisesRegex(ValueError, 'LEASE_EXISTS.*EVIDENCE_CAPTURE_FAILED'):
                    vm.run_resource(['ssh'], 'python', 'guest', root, {})
            self.assertFalse((root / 'receipt.json').exists())
            self.assertFalse(json.loads((root / 'resource-capture-failure.json').read_text())['cleanup_verified'])

    def test_malformed_capture_preserves_preflight_diagnostic(self):
        import json, tempfile
        malformed = [{}, [], {'files': [], 'postcheck': {}},
                     {'files': {}, 'postcheck': []},
                     {'files': {'receipt.json': {'body': [], 'sha256': 'bad'}}, 'postcheck': {}},
                     {'files': {'../escape': {'body': 'x', 'sha256': 'bad'}}, 'postcheck': {}}]
        for payload in malformed:
            with self.subTest(payload=payload), tempfile.TemporaryDirectory(dir=vm.SCRATCH) as directory:
                root = Path(directory)
                def failed_run(*args, **kwargs):
                    kwargs['stdout'].write(json.dumps(dict(stage='preflight', error_code='LEASE_EXISTS',
                        protocol_complete=False, budget_assessed=False)))
                    return subprocess.CompletedProcess([], 2)
                with patch.object(vm.subprocess, 'run', side_effect=failed_run), \
                        patch.object(vm, 'run', return_value=subprocess.CompletedProcess([], 0, stdout=json.dumps(payload))):
                    with self.assertRaisesRegex(ValueError, 'LEASE_EXISTS.*EVIDENCE_CAPTURE_FAILED'):
                        vm.run_resource(['ssh'], 'python', 'guest', root, {})
                self.assertFalse((root / 'receipt.json').exists())
                self.assertTrue((root / 'resource-capture-failure.json').is_file())

    def test_verified_protocol_and_cleanup_pass(self):
        data, manifest = self.evidence()
        self.assertTrue(self.check(data, manifest)['passed'])

    def test_timeout_retains_failure_and_attempts_evidence_capture(self):
        import json, tempfile
        data, manifest = self.evidence()
        with tempfile.TemporaryDirectory(dir=vm.SCRATCH) as directory:
            root = Path(directory)
            with patch.object(vm.subprocess, 'run', side_effect=subprocess.TimeoutExpired('ssh', 6600)), \
                    patch.object(vm, 'run', return_value=subprocess.CompletedProcess([], 0, stdout=json.dumps(data))) as capture:
                with self.assertRaises(ValueError):
                    vm.run_resource(['ssh'], 'python', 'guest', root, manifest)
            self.assertEqual(capture.call_count, 1)
            self.assertTrue((root / 'resource-receipt.json').is_file())
            failure = json.loads((root / 'resource-transport-failure.json').read_text())
            self.assertFalse(failure['passed'])
            self.assertFalse(failure['cleanup_verified'])
            self.assertFalse((root / 'receipt.json').exists())

    def test_sample_identity_must_match_recorded_target(self):
        import json, hashlib
        data, manifest = self.evidence()
        for target in (dict(pid=999999, start=987654321), dict(pid=10, start=124), {}):
            body = json.dumps(target)
            data['files']['target.json'] = dict(body=body, sha256=hashlib.sha256(body.encode()).hexdigest())
            with self.subTest(target=target), self.assertRaises(ValueError):
                self.check(data, manifest)

    def test_missing_failed_or_mixed_run_evidence_rejected(self):
        import copy, json, hashlib
        data, manifest = self.evidence()
        variants=[]
        changed=copy.deepcopy(data);changed['postcheck']['baseline_unchanged']=False;variants.append(changed)
        changed=copy.deepcopy(data);del changed['files']['target.json'];variants.append(changed)
        changed=copy.deepcopy(data);changed['files']['receipt.json']['sha256']='different';variants.append(changed)
        changed=copy.deepcopy(data);receipt=json.loads(changed['files']['receipt.json']['body']);receipt['run_id']='run-2'
        body=json.dumps(receipt);changed['files']['receipt.json']={'body':body,'sha256':hashlib.sha256(body.encode()).hexdigest()};variants.append(changed)
        changed=copy.deepcopy(data);m=json.loads(changed['files']['manifest.json']['body']);m['files']={}
        body=json.dumps(m);changed['files']['manifest.json']={'body':body,'sha256':hashlib.sha256(body.encode()).hexdigest()};variants.append(changed)
        for changed in variants:
            with self.subTest(), self.assertRaises(ValueError): self.check(changed, manifest)
        with self.assertRaises(ValueError): self.check(data, manifest, exit_code=2)


class UiSmokeCompletionTests(unittest.TestCase):
    def fake_binary(self, directory):
        import sys
        binary = Path(directory) / 'fake-agentisland'
        binary.write_text(f'''#!{sys.executable}
import json, os, pathlib, signal, time
tmp = pathlib.Path(os.environ['TMPDIR'])
pid = os.getpid()
log = tmp / f"agentisland-test-{{pid}}.log"
times = tmp / f"smoke-times-{{pid}}.json"
log.write_text('')
mode = os.environ.get('FAKE_SMOKE_MODE', 'delayed-done')
def terminate(signum, frame):
    try:
        record = json.loads(times.read_text()) if times.exists() else {{}}
    except (OSError, ValueError):
        record = {{}}
    record['terminated'] = time.monotonic()
    times.write_text(json.dumps(record))
    raise SystemExit(0)
signal.signal(signal.SIGTERM, terminate)
time.sleep(float(os.environ.get('FAKE_SMOKE_DELAY', '0.5')))
state = 'done' if mode == 'delayed-done' else 'running'
records = {{
    'island': {{'found': {{'[data-analytics]': 1}}, 'errs': []}},
    'sidebar': {{'found': {{'[data-nav]': 1}}, 'errs': [], 'activeNav': '待办', 'firstNav': '监控'}},
    'workbench': {{'found': {{'[data-wb-nav]': 1}}, 'errs': [],
                  'emptyState': {{'monitorBox': True, 'runningAgents': 0, 'emptyEl': True,
                                  'text': '暂无在线智能体', 'box': 100}}}},
}}
lines = ''.join('[webview] SMOKE_RESULT ' + label + ' ' +
                json.dumps(dict(state=state, steps=[], **record), ensure_ascii=False,
                           separators=(',', ':')) + '\\n'
                for label, record in records.items())
times.write_text(json.dumps({{'completed': time.monotonic()}}))
with log.open('a') as stream:
    stream.write(lines)
    stream.flush()
while True:
    time.sleep(0.2)
''')
        binary.chmod(0o755)
        return binary

    def run_smoke(self, directory, mode, run_ms):
        import os, subprocess, time
        root = Path(__file__).resolve().parent.parent
        fake = self.fake_binary(directory)
        temp = str(Path(directory)) + os.sep
        env = dict(os.environ, TMPDIR=temp, UI_SMOKE_BIN=str(fake),
                   UI_SMOKE_RUN_MS=str(run_ms), FAKE_SMOKE_MODE=mode,
                   FAKE_SMOKE_DELAY='0.5')
        started = time.monotonic()
        result = subprocess.run(['bash', str(root / 'scripts/ui-smoke.sh'), '--isolated-session'],
                                cwd=root, env=env, capture_output=True, text=True, timeout=12)
        return result, time.monotonic() - started, Path(directory)

    def test_late_done_results_end_the_smoke_without_waiting_out_the_full_timeout(self):
        import json, tempfile
        with tempfile.TemporaryDirectory() as directory:
            result, elapsed, root = self.run_smoke(directory, 'delayed-done', 8000)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertIn('✓ UI 冒烟通过', result.stdout)
            timing_files = list(root.glob('smoke-times-*.json'))
            self.assertEqual(len(timing_files), 1)
            timing = json.loads(timing_files[0].read_text())
            self.assertLess(timing['terminated'] - timing['completed'], 2.0,
                            '所有窗口回报后应立即结束，不应继续睡满固定窗口')
            self.assertLess(elapsed, 6.5,
                            '模拟的冷启动结果已在 0.5 秒后完成，冒烟不应继续等待 8 秒')

    def test_running_results_still_fail_at_the_bounded_deadline(self):
        import json, tempfile
        with tempfile.TemporaryDirectory() as directory:
            result, elapsed, root = self.run_smoke(directory, 'running', 3000)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('没跑完', result.stdout)
            self.assertNotIn('✓ UI 冒烟通过', result.stdout)
            timing_files = list(root.glob('smoke-times-*.json'))
            self.assertEqual(len(timing_files), 1)
            timing = json.loads(timing_files[0].read_text())
            self.assertGreater(timing['terminated'] - timing['completed'], 1.0)
            self.assertLess(elapsed, 5.0, '未完成结果必须在设定上限内失败')


if __name__ == '__main__':
    unittest.main()

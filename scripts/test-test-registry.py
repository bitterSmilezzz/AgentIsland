#!/usr/bin/env python3
"""Ensure test discovery, variants and profiles remain connected to the runner."""
import json
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts/automation'))
import pipeline

BEGIN_MARK = '<!-- generated:requirement-check-mapping:begin -->'
END_MARK = '<!-- generated:requirement-check-mapping:end -->'
HOST_OS = 'windows' if sys.platform == 'win32' else sys.platform

# The tests gw03.ingress deliberately leaves to gw11.stream / gw11.serve, listed
# here so the exemption has a negative control that does not just read the field
# back from the registry.
REAL_STREAM_NAMES = ['TestStreamChatUpstreamToMessagesClient', 'TestStreamMessagesUpstreamToChatClient', 'TestStreamMessagesNativePassthrough', 'TestStreamWithoutTerminatorIsInterrupted', 'TestStreamUnconvertibleFrameEndsWithError']
REAL_SERVER_NAMES = ['TestUnauthorizedRejected', 'TestNonStreamingSuccess', 'TestStreamingPassThroughAndDone', 'TestUpstreamErrorStatus', 'TestMalformedUpstreamJSON', 'TestJSONRedactionOnlyStrings', 'TestJSONRedactionRejectsInvalidBody', 'TestLedgerHasIntentAndResult', 'TestNewRejectsMissingLedgerOrResolver']




def unreached_packages(checks, root=None):
    """Report test files whose package the command never names.

    A -run pattern can name a test that lives in a package the command does not
    pass to go test. The test then never runs at all, and the check reports
    success while its declared file sits untouched. This is the sibling of
    unselected_tests and needs its own rule: the pattern check passes because
    the name matches, and the older rules pass because the file exists.

    Only *_test.go files are judged. A declared testdata fixture or a spec
    document is not runnable and carries no claim about package scope.

    """
    root = root or ROOT
    errors = []
    for cid, entry in checks.items():
        command = entry.get('command') or []
        if not command or command[0] != 'go' or 'test' not in command:
            continue
        module_root = '.'
        if '-C' in command and command.index('-C') + 1 < len(command):
            module_root = command[command.index('-C') + 1].rstrip('/')
        packages = []
        for part in command[command.index('test') + 1:]:
            if not part.startswith('./'):
                continue
            packages.append(part.rstrip('/')[2:])
        if any(package == '...' for package in packages):
            continue
        for path in entry.get('test_files') or []:
            if not path.endswith('_test.go'):
                continue
            target = root / path
            if not target.is_file():
                continue
            prefix = module_root + '/'
            if not path.startswith(prefix):
                errors.append(f'{cid}: {path} is outside the module {module_root} the command runs in')
                continue
            directory = path[len(prefix):].rsplit('/', 1)[0]
            if directory not in packages:
                names = ', '.join('./' + package + '/' for package in packages) or '(none)'
                errors.append(f'{cid}: {path} lives in ./{directory}/, which the command never passes '
                               f'(it runs {names})')
    return errors


def unselected_tests(checks, root=None):
    """Report declared tests that the check's own -run pattern never selects.

    Kept as a plain function rather than inline in the test method so the
    negative controls below can call the same code. A rule asserted only by
    'this list is empty' proves nothing about whether the rule can reject
    anything; the sibling rule in this file had that shape and let twenty-five
    checks ship with most of their declared tests unselected.

    """
    root = root or ROOT
    errors = []
    for cid, entry in checks.items():
        command = entry.get('command') or []
        if not command or command[0] != 'go' or 'test' not in command:
            continue
        patterns = []
        for index, part in enumerate(command):
            if part == '-run' and index + 1 < len(command):
                patterns.append(command[index + 1])
        if not patterns:
            continue
        for path in entry.get('test_files') or []:
            target = root / path
            if not target.is_file():
                continue
            corpus = target.read_text(encoding='utf-8')
            names = [line.split('func ')[1].split('(')[0]
                     for line in corpus.splitlines()
                     if line.startswith('func Test') and not line.startswith('func TestMain')]
            if not names:
                continue
            missed = [name for name in names
                      if not any(re.search(pattern, name) for pattern in patterns)]
            # A file can be declared by more than one check when the two split it
            # by scenario (gw03.ingress owns the ingress half of stream_test.go,
            # gw11.stream owns the translation half). Narrowing there is correct,
            # so the exemption names the exact tests instead of relaxing the rule
            # for the whole file: anything not named still has to be selected.
            exempt = set(entry.get('run_exempt_tests') or [])
            missed = [name for name in missed if name not in exempt]
            if missed:
                errors.append(f'{cid}: {path} declares {len(missed)} test(s) the -run pattern never selects: '
                               f'{path}: {", ".join(missed[:4])}')
    return errors


def discover(root):
    scripts = root / 'scripts'
    found = {str(path.relative_to(root)) for pattern in ('test-*.py', 'test-*.mjs', 'test-*.sh') for path in scripts.rglob(pattern) if '__pycache__' not in path.parts and 'node_modules' not in path.parts}
    # Go is the only implementation on this line (ADR 0046): every *_test.go is a
    # test file that has to be owned by exactly one registered check, the same
    # way the Rust modules used to be.
    for directory in ('go-core', 'go-desktop'):
        package = root / directory
        found.update(str(path.relative_to(root)) for path in package.rglob('*_test.go')
                     if 'testdata' not in path.parts and 'node_modules' not in path.parts)
    return found


def audit_declared_files_are_committed(root, registry):
    """Every test_files entry must exist in the committed HEAD tree.

    This is deliberately NOT the rule that was withdrawn earlier. That one used
    `git ls-files` — the index — and therefore failed ordinary work-in-progress
    (a file you have staged but not committed is a normal state, not a defect)
    while still being unable to prove the remote CI could run it.

    Two things are different here:
      - The question is "is this in HEAD", not "is this staged". Uncommitted work
        stays green; only a file that was *never* committed is reported.
      - It exists because a real defect got through: a new test file named
        policy_credentials_test.go was matched by `.gitignore`'s `*credentials*`
        rule, so it was never added. `git status` looked clean, every local gate
        passed, and CI would have failed looking for a check whose test file did
        not exist. The registry was already pointing at it.

    Chinese filenames force two details: `core.quotepath=false` (otherwise git
    octal-escapes them and the comparison misses real entries) and `-z` with NUL
    separation (otherwise a quoted name could contain a newline and split into
    two apparent entries).
    """
    try:
        listing = subprocess.run(
            ['git', '-c', 'core.quotepath=false', 'ls-tree', '-r', '-z', '--name-only', 'HEAD'],
            cwd=root, capture_output=True, text=True)
    except OSError as error:
        return [f'cannot read the committed tree: {error}']
    if listing.returncode != 0:
        # No HEAD (fresh repository) or git unavailable: say so rather than pass.
        return [f'cannot read the committed tree: {listing.stderr.strip() or listing.returncode}']
    committed = {name for name in listing.stdout.split('\0') if name}
    errors = []
    for cid, entry in registry['checks'].items():
        for path in entry.get('test_files') or []:
            if path not in committed:
                errors.append(f'{cid} declares a test file that is not committed: {path}')
    return errors


def workflow_jobs(workflow):
    """Read the repository's explicit job and step layout."""
    jobs = {}
    job = step = body_indent = None
    in_jobs = False
    for line in (workflow or '').splitlines():
        if not line.strip() or line.lstrip().startswith('#'):
            continue
        indent = len(line) - len(line.lstrip(' '))
        if indent == 0:
            in_jobs = line == 'jobs:'
            job = step = body_indent = None
        if not in_jobs:
            continue
        if body_indent is not None and indent > body_indent:
            step['run'].append(line.strip())
            continue
        body_indent = None
        match = re.fullmatch(r'  ([\w-]+):', line)
        if match:
            job = {'steps': [], 'runs_on': '', 'conditional': False}
            jobs[match[1]] = job
            step = None
            continue
        if job is None:
            continue
        value = line.strip()
        if indent == 4:
            if value.startswith('runs-on:'):
                job['runs_on'] = value[8:].strip()
            if value.startswith(('if:', 'continue-on-error:')):
                job['conditional'] = True
            step = None
            continue
        if indent == 6 and value.startswith('- '):
            step = {'run': [], 'uses': '', 'conditional': False}
            job['steps'].append(step)
            value = value[2:]
        elif step is None or indent != 8:
            continue
        if value.startswith(('if:', 'continue-on-error:')):
            step['conditional'] = True
        if value.startswith('uses:'):
            step['uses'] = value[5:].strip()
        if value.startswith('run:'):
            command = value[4:].strip()
            if command in ('|', '|-', '|+', '>', '>-', '>+'):
                body_indent = 8
            else:
                step['run'].append(command)
    return jobs


def audit_ci_prerequisites(registry, jobs):
    """Require exact, unconditional installation steps before consumers."""
    needs_npm = any('npm' in (registry['checks'][cid].get('external_requirement') or '')
                    for cid in registry['profiles'].get('ci', []))
    if not needs_npm:
        return []
    if not jobs:
        return ['CI prerequisite: workflow is missing']
    errors = []
    consumers = 0
    allowed_installs = {
        ('npm', 'ci'): 'npm ci',
        ('npx', '--no-install', 'playwright', 'install', 'chromium'): 'playwright chromium',
    }
    for job in jobs.values():
        installed = set()
        for step in job['steps']:
            parsed = []
            for command in step['run']:
                try:
                    argv = shlex.split(command, comments=True)
                except ValueError:
                    argv = []
                if ('scripts/automation/pipeline.py' in argv and '--profile' in argv
                        and argv[argv.index('--profile') + 1:][:1] == ['ci']):
                    consumers += 1
                    missing = {'npm ci', 'playwright chromium'} - installed
                    if missing:
                        errors.append('CI prerequisite: missing earlier unconditional install: '
                                      + ', '.join(sorted(missing)))
                parsed.append(tuple(argv))
            # Accept dedicated install steps only. A matching line inside a heredoc,
            # `if false`, function, or other shell control flow is not execution proof.
            if (not step['conditional'] and parsed
                    and all(command in allowed_installs for command in parsed)):
                installed.update(allowed_installs[command] for command in parsed)
    if not consumers:
        errors.append('CI prerequisite: no supported job runs the ci profile')
    return errors


def audit_windows_hook_proof(registry, jobs):
    cid = 'plan.windows-hook-proof'
    check = registry['checks'].get(cid)
    if check is None or cid not in registry['profiles'].get('windows', []):
        return [f'Windows hook proof: {cid} must be registered in the windows profile']
    job = jobs.get('windows')
    if (job is None or job['conditional']
            or not re.fullmatch(r'windows-(?:latest|[0-9]+)', job['runs_on'])):
        return ['Windows hook proof: missing unconditional Windows runner']
    expected = [shlex.join(check['command'])]
    core_command = shlex.join(registry['checks']['go.core']['command'])
    python_ready = False
    core_suite_seen = False
    for step in job['steps']:
        if core_command in step['run']:
            core_suite_seen = True
        if step['conditional']:
            continue
        if re.fullmatch(r'actions/setup-python@[\w.-]+', step['uses']):
            python_ready = True
        if step['run'] == expected:
            if core_suite_seen:
                return ['Windows hook proof: must run before the Windows core suite']
            return [] if python_ready else ['Windows hook proof: missing earlier Python setup']
    return ['Windows hook proof: missing required registered command in the Windows job']


def audit_matrix_layers(registry, root):
    """The matrix 层 column is the single statement of which layers cover a requirement.

    Validate it instead of keeping a second copy in the registry: tokens must be known
    layers, and every requirement must appear exactly once.
    """
    matrix = root / 'docs/spec/需求测试矩阵.md'
    if not matrix.is_file():
        return []
    errors = []
    body = matrix.read_text(encoding='utf-8').split(BEGIN_MARK)[0]
    known = set(registry['gates'])
    seen = {}
    for line in body.splitlines():
        cells = [cell.strip() for cell in line.strip().strip('|').split('|')]
        if len(cells) != 4 or not re.fullmatch(r'(?:SUP|GW|TASK|NOT|AUTO|SEC|OPS)-\d+', cells[0]):
            continue
        rid, layers = cells[0], cells[3]
        seen[rid] = seen.get(rid, 0) + 1
        for token in layers.split('/'):
            token = token if token.startswith('L') else f'L{token}'
            if token not in known:
                errors.append(f'{rid} 层列出现未知测试层: {token}')
    for rid in registry['requirements']:
        if seen.get(rid, 0) != 1:
            errors.append(f'{rid} must appear exactly once in the matrix scenario table '
                          f'(found {seen.get(rid, 0)})')
    for rid in sorted(set(seen) - set(registry['requirements'])):
        errors.append(f'matrix scenario table lists unknown requirement: {rid}')
    return errors


def audit(registry, discovered, root=ROOT):
    errors = []
    # A check id is a stable handle quoted from coverage notes, commit messages and
    # reviews. A hand-typed placeholder that never got substituted reads as a real
    # id but matches nothing: {{gate}} looked correct in the diff and shipped in
    # the registry twice. Enforce the shape instead of trusting the author.
    for cid in registry['checks']:
        if not re.match(r'^[a-z0-9][a-z0-9._-]*$', cid):
            errors.append(f'check id is not a plain identifier: {cid}')
    declared = {p for entry in registry['checks'].values() for p in entry.get('test_files', [])}
    for path in sorted(discovered - declared):
        errors.append(f'unregistered test: {path}')
    for path in sorted(declared):
        if not (root / path).is_file():
            errors.append(f'missing test: {path}')
    # One test file must map to exactly one check id, unless the extra ids are declared
    # shell variants (same script, different command_env). An undeclared second id lets
    # two gates drift apart silently: one gets fixed, the other keeps stale assertions
    # and still reports green.
    owners: dict[str, list[str]] = {}
    for cid, entry in registry['checks'].items():
        for path in entry.get('test_files', []):
            owners.setdefault(path, []).append(cid)
    for path, cids in sorted(owners.items()):
        if len(cids) < 2:
            continue
        variants = {cid for cid in cids if registry['checks'][cid].get('command_env')}
        base = set(cids) - variants
        if len(base) > 1:
            errors.append(f'duplicate check ids for {path}: {", ".join(sorted(base))}')
        for cid in sorted(variants):
            if not registry['checks'][cid].get('command_env'):
                errors.append(f'variant check without command_env: {cid}')
    # A coverage note that names a source file must still exist: stale notes claimed
    # deleted symbols as evidence, which is worse than saying nothing.
    for rid, entry in registry['requirements'].items():
        note = entry.get('coverage_note', '')
        for name in re.findall(r'[\w./-]+\.go(?![A-Za-z0-9_])', note):
            if not (root / name).is_file():
                errors.append(f'{rid} coverage note references missing source: {name}')
    # `requirements[].gates` 曾是「该需求由哪些测试层验收」的第二份手写副本：
    # 矩阵的场景表里已经有「层」列，两份独立维护，实测 36 项里 26 项不一致。
    # 该字段全仓无消费者（只被 pipeline 做形状校验），删掉比同步更诚实——
    # 与先前的 `maps_to_requirement` 同一处置。这里防止它再长回来。
    for rid, entry in registry['requirements'].items():
        if 'gates' in entry:
            errors.append(
                f'{rid} still carries gates: the matrix 层 column is the single statement '
                'of which layers cover a requirement, and a copy here only drifts')
    errors.extend(audit_matrix_layers(registry, root))
    # `maps_to_requirement` was a second copy of the check->requirement mapping that
    # nothing ever read: `evidence.py` builds coverage from `requirements[].checks`
    # alone. One check can serve several requirements, so the copy silently kept only
    # the first one and drifted (task01.detailnav and ops01.measuremem both claimed a
    # single requirement while actually serving two). Deleted rather than kept in sync;
    # this keeps it from coming back as a stale duplicate.
    for cid, entry in registry['checks'].items():
        if 'maps_to_requirement' in entry:
            errors.append(
                f'{cid} still carries maps_to_requirement: the authoritative mapping is '
                'requirements[].checks, and a second copy only drifts')
    # `audit_ref` points a reader at the audit document behind a requirement. Nothing
    # executes it, so a renamed or deleted document leaves a reference that still looks
    # valid — worse than no reference, because it is trusted without being checked.
    for rid, entry in registry['requirements'].items():
        ref = entry.get('audit_ref')
        if not ref:
            continue
        target = re.match(r'[\w./-]+\.(?:md|py|rs|sh|json)', ref)
        if not target or not (root / target.group(0)).is_file():
            errors.append(f'{rid} audit_ref references missing document: {ref}')
    profiles = registry['profiles']
    selected = {cid for ids in profiles.values() if isinstance(ids, list) for cid in ids}
    for cid in registry['checks']:
        if cid not in selected:
            errors.append(f'check has no profile: {cid}')
    # ⚠️ 这里**故意不检查「文件是否已入库」**。
    #
    # 那条判据做过、被撤回过一次（见 docs/测试自动化交付.md 的 `automation.tracked`）：
    # `git ls-files` 只证明索引登记——暂存未提交也会通过，**证明不了远端 CI 能跑通**；
    # 而它会把正常的未提交开发状态判成代码失败，让每次本地反馈都红，直到提交范围敲定。
    # 「干净检出能否跑通」是分发完整性问题，只能由远端 Actions 的真实结果回答。
    #
    # The withdrawn rule (see docs/测试自动化交付.md 的 automation.tracked) asked git
    # whether a file was *staged*. This one asks whether it is in the commit, which
    # is the question that caught the .gitignore-swallowed test file.
    errors.extend(audit_declared_files_are_committed(root, registry))
    workflow = root / '.github/workflows/build.yml'
    jobs = workflow_jobs(workflow.read_text(encoding='utf-8') if workflow.is_file() else None)
    errors.extend(audit_ci_prerequisites(registry, jobs))
    errors.extend(audit_windows_hook_proof(registry, jobs))
    baseline = root / 'docs/需求.md'
    if baseline.is_file():
        requirements = set(re.findall(r'^\| ((?:SUP|GW|TASK|NOT|AUTO|SEC|OPS)-\d+) \|', baseline.read_text(), re.M))
        if set(registry['requirements']) != requirements:
            errors.append('requirement IDs differ from the requirement baseline')
    required_variants = {
        'shell.workbench': {'TEST_NAVIGATION_SHELL': 'workbench'},
        'sup05.deeplink.workbench': {'TEST_NAVIGATION_SHELL': 'workbench'},
        'sup05.deeplink.cold': {'TEST_COLD_NAVIGATION': '1'},
    }
    for cid, required in required_variants.items():
        if cid not in profiles['ci'] or registry['checks'].get(cid, {}).get('command_env') != required:
            errors.append('required shell variant missing')
    for name, ids in profiles.items():
        if not isinstance(ids, list):
            continue
        for cid in ids:
            if cid not in registry['checks']:
                errors.append(f'profile {name} references unknown check: {cid}')
    # An opt-in check must not be reachable from a profile that runs unattended.
    for cid, entry in registry['checks'].items():
        required = entry.get('requires_env')
        if isinstance(required, dict) and cid in profiles['ci']:
            errors.append(f'opt-in check must stay out of ci: {cid}')
    # Browser gates must go through the pinned-runtime wrapper, never the raw script.
    for cid in profiles['browser']:
        if registry['checks'][cid]['command'][1] != 'scripts/automation/browser-check.mjs':
            errors.append(f'browser check bypasses the pinned runtime: {cid}')
    # A profile may only exist while the tool it drives exists.
    for name, driver in (('native', 'scripts/native-gates-vm.py'),
                         ('soak', 'scripts/native-gates-vm.py'),
                         ('package', 'scripts/package-app.sh'),
                         ('release', 'scripts/release.sh')):
        if name in profiles and not (root / driver).is_file():
            errors.append(f'profile {name} survives its missing driver: {driver}')
    # The matrix's generated mapping must match the registry, or the document claims a
    # coverage picture the gate does not implement.
    matrix = root / 'docs/需求测试矩阵.md'
    if matrix.is_file():
        text = matrix.read_text(encoding='utf-8')
        if BEGIN_MARK not in text or END_MARK not in text:
            errors.append('requirement matrix is missing its generated mapping block')
        else:
            block = text[text.index(BEGIN_MARK):text.index(END_MARK)]
            for cid, entry in registry['checks'].items():
                if f'`{cid}`' not in block:
                    errors.append(f'registry check absent from the matrix mapping: {cid}')
            for rid, entry in registry['requirements'].items():
                if not entry.get('checks') and f'| {rid} | planned' not in block:
                    errors.append(f'planned requirement absent from the matrix mapping: {rid}')
    return errors


class RegistryTests(unittest.TestCase):
    def setUp(self):
        self.registry = pipeline.load_registry()
        self.discovered = discover(ROOT)

    def test_matrix_regeneration_is_idempotent_and_preserves_following_content(self):
        # Exercise the actual CLI against a disposable repository; the separator and
        # handwritten section after END belong to the document, not the renderer.
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            script = root / 'scripts/automation/render-matrix.py'
            script.parent.mkdir(parents=True)
            script.write_bytes((ROOT / 'scripts/automation/render-matrix.py').read_bytes())
            (script.parent / 'registry.json').write_text(json.dumps({
                'profiles': {'ci': ['check.one']},
                'checks': {'check.one': {}},
                'requirements': {'TASK-01': {'checks': ['check.one']}},
            }), encoding='utf-8')
            matrix = root / 'docs/需求测试矩阵.md'
            matrix.parent.mkdir()
            prefix = '# 人工编写的场景\n\n'
            suffix = '\n\n## 后续手写内容\n保留原样。\n'
            matrix.write_text(prefix + BEGIN_MARK + '\n旧内容\n' + END_MARK + suffix,
                              encoding='utf-8')
            for _ in range(2):
                subprocess.run([sys.executable, str(script), '--write'], check=True,
                               capture_output=True, text=True)
                current = matrix.read_bytes()
                self.assertTrue(current.startswith(prefix.encode('utf-8')))
                self.assertTrue(current.endswith((END_MARK + suffix).encode('utf-8')))
                if _ == 0:
                    first = current
                else:
                    self.assertEqual(current, first)
            subprocess.run([sys.executable, str(script)], check=True,
                           capture_output=True, text=True)

    def test_no_profile_is_an_unreferenced_alias(self):
        # A profile that duplicates another profile's exact contents advertises
        # coverage no run ever produces; recovery was exactly that before it was
        # removed. A distinct profile is only honest if it really differs.
        profiles = self.registry['profiles']
        seen: dict[tuple, str] = {}
        for name, ids in profiles.items():
            if not isinstance(ids, list):
                continue
            with self.subTest(profile=name):
                key = tuple(ids)
                self.assertNotIn(key, seen,
                                 f"{name} duplicates {seen.get(key)} exactly")
                seen[key] = name
        # Profiles that no script or document names cannot be run by anyone.
        roots = [ROOT / 'scripts', ROOT / 'docs', ROOT / '.github']
        text = "\n".join(path.read_text(encoding='utf-8', errors='ignore')
                         for root in roots if root.is_dir()
                         for path in root.rglob('*') if path.is_file()
                         and path.suffix in ('.sh', '.py', '.yml', '.md'))
        for name in profiles:
            if not isinstance(profiles[name], list):
                continue
            with self.subTest(caller=name):
                self.assertIn(name, text, f"no caller mentions profile: {name}")

    def test_a_long_protocol_declares_its_own_timeout_budget(self):
        # A check whose protocol legitimately outruns the profile default must
        # declare a longer budget, otherwise it can only ever report "timeout".
        for cid, entry in self.registry['checks'].items():
            with self.subTest(check=cid):
                if 'timeout_seconds' in entry:
                    self.assertIs(type(entry['timeout_seconds']), int)
                    self.assertTrue(60 <= entry['timeout_seconds'] <= 86400)
        for mutate in (lambda e: e.update(timeout_seconds=0),
                       lambda e: e.update(timeout_seconds='soon'),
                       lambda e: e.update(timeout_seconds=99999)):
            registry = json.loads(json.dumps(self.registry))
            mutate(registry['checks']['go.core'])
            with self.assertRaises(pipeline.PipelineError):
                pipeline.validate_registry(registry)

    def test_go_run_pattern_names_at_least_one_declared_test(self):
        # A check that filters with -run only runs tests whose name matches. When
        # none of the names exist, go test prints [no tests to run] and exits 0,
        # so the gate covers nothing while reporting success. gw04.select shipped
        # exactly that for its whole config package: six test files declared,
        # zero tests matched.
        #
        # The rule is deliberately per command, not per name: a pattern may
        # list names that live in one of several packages, and a package with
        # no match is not a defect as long as the command runs something.
        errors = []
        for cid, entry in self.registry['checks'].items():
            command = entry.get('command') or []
            if not command or command[0] != 'go' or 'test' not in command:
                continue
            if '-run' not in command:
                continue
            index = command.index('-run')
            if index + 1 >= len(command):
                continue
            names = [n.lstrip('^(').rstrip('$)') for n in command[index + 1].strip('()').split(chr(124)) if n.lstrip('^(').rstrip('$)')]
            if not names:
                continue
            found = False
            for path in entry.get('test_files') or []:
                target = ROOT / path
                if not target.is_file():
                    continue
                corpus = target.read_text(encoding='utf-8')
                if any(name in corpus for name in names):
                    found = True
                    break
            if not found:
                errors.append(cid + ': -run matches no test in any declared file')
        self.assertEqual(errors, [])

    def test_the_handoff_counter_gate_rejects_drift(self):
        # The generator is registered as a check, so it runs; but a rule that only
        # asserts "exit 0" would pass even if the comparison never happened. This
        # drives the comparison directly: mutate one counter in a copy of the
        # document and require the same code path to report it.
        import importlib.util
        spec = importlib.util.spec_from_file_location(
            "handoff_counters", ROOT / "scripts/automation/render-handoff-counters.py")
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        registry = json.loads((ROOT / "scripts/automation/registry.json").read_text(encoding="utf-8"))
        expected = module.rows(registry)
        self.assertIn(module.BEGIN, expected)
        self.assertIn(module.END, expected)

        document = (ROOT / "docs/agent/HANDOFF.md").read_text(encoding="utf-8")
        current = document[document.index(module.BEGIN):document.index(module.END) + len(module.END)]
        self.assertEqual(current, expected, "the committed document must already match")

        # One digit changed must break equality. This is the mutation: it would
        # survive if the gate compared anything other than the rendered block.
        self.assertNotEqual(current.replace("已完成 7", "已完成 8", 1), expected)
        # A missing block is a distinct failure, not an empty comparison.
        self.assertNotIn(module.BEGIN, document.replace(module.BEGIN, ""))

    def test_go_run_pattern_selects_every_test_in_its_declared_files(self):
        # The sibling rule above only says "the pattern matches something". That is
        # too weak to be a guarantee: a check can select one test out of twenty and
        # still pass it, so every assertion in the other nineteen is unattributed —
        # delete them and the check that names the file stays green.
        #
        # This is not hypothetical. gw02.readbounds declared five new boundary tests
        # while its command still ran -run ^TestGetJSON, so those five were pinned
        # in name only; the independent review caught it by deleting them and
        # watching the check pass. A scan of the registry found the same shape in
        # twenty-five checks, including gw13.pricing (7 of 13 selected),
        # task05.writeback (20 of 43) and gw03.ingress (2 of 18).
        #
        # Scope, deliberately narrow:
        #   - only commands whose first word is go; node/python checks are out of
        #     reach of this rule.
        #   - only when a -run pattern exists at all. A command without -run runs
        #     the whole package, which the sibling rule covers.
        #   - TestMain is excluded: it is not a test, and it never matches -run.
        #   - a file with no tests at all carries no claim, so it is skipped.
        #   - several -run flags are joined as alternatives, because go ORs them.
        errors = unselected_tests(self.registry['checks'])
        self.assertEqual(errors, [], 'a -run pattern must select every test it declares')

    def test_declared_test_files_do_not_skip_on_a_tracked_golden(self):
        # A check that returns 0 while its tests skipped has proven nothing. The
        # golden-missing skips were the biggest single source of that shape:
        # twenty-two sites across twenty files, all reading a testdata file that
        # is tracked in the repository.
        #
        # The distinction that matters: a skip for an unsupported platform is
        # honest (the test cannot run here), but a skip for a missing tracked file
        # is not -- the file's absence means a broken checkout, and "broken
        # checkout" must fail, not quietly turn the check green. It also removes
        # the cheapest way to make a stubborn gate pass: delete the golden.
        #
        # Only the skip-for-missing-golden shape is forbidden. Platform skips
        # (symlinks, Windows developer mode) stay allowed and are visible in the
        # junit output as SKIP lines.
        errors = []
        for cid, entry in self.registry['checks'].items():
            for path in entry.get('test_files') or []:
                if not path.endswith('_test.go'):
                    continue
                target = ROOT / path
                if not target.is_file():
                    continue
                for number, line in enumerate(target.read_text(encoding='utf-8').splitlines(), 1):
                    if 'Skip' not in line:
                        continue
                    if 'golden' not in line.lower():
                        continue
                    errors.append(f'{cid}: {path}:{number} skips when a tracked golden is missing: '
                                  f'{line.strip()}')
        self.assertEqual(errors, [], 'a missing tracked golden must fail, not skip')

    def test_the_golden_rule_separates_tracked_files_from_platform_gaps(self):
        # Negative controls, both directions: the golden skip is reported, and a
        # platform skip is not.
        golden_skip = '\t\tif err != nil {\n\t\t\tt.Skipf("golden missing: %v", err)'
        platform_skip = '\t\tif err != nil {\n\t\t\tt.Skipf("symlink unavailable: %v", err)'
        platform_win = '\t\t\tt.Skip("creating a Windows symlink requires developer mode")'
        def flagged(corpus):
            return [line for line in corpus.splitlines()
                    if 'Skip' in line and 'golden' in line.lower()]
        self.assertEqual(len(flagged(golden_skip)), 1)
        self.assertEqual(flagged(platform_skip), [])
        self.assertEqual(flagged(platform_win), [])
        # And the live tree must be clean in the same sense the rule measures.
        errors = []
        for line in (ROOT / 'go-core/provider/models_test.go').read_text(encoding='utf-8').splitlines():
            if 'Skip' in line and 'golden' in line.lower():
                errors.append(line)
        self.assertEqual(errors, [])

    def test_every_go_check_disables_the_test_result_cache(self):
        # go test caches a passing result keyed on the package content. The cache
        # is honest about content: change the source and it reruns. What it does
        # not carry is "this run executed it now". For a gate that distinction
        # matters, because the evidence bundle is the proof that this commit was
        # exercised under this runner, on this platform, with this load.
        #
        # It matters most exactly where the tests are least hermetic. gw11.serve
        # runs ./gateway/server/ whole, and that package has listen_loopback_test.go,
        # shutdown_drain_test.go and upstream_tls_test.go: real sockets, real TLS
        # handshakes and drain timing. Nine checks shipped without -count=1, so on a
        # commit that only touched docs or the registry the gate reported those
        # concurrency-sensitive suites as passing while go test printed "(cached)".
        #
        # -count=1 is the documented way to say "run it, do not consult the cache".
        # The rule is checked per command, and a -v or an explicit -count also
        # counts, because either one is already a deliberate rerun request.
        errors = []
        for cid, entry in self.registry['checks'].items():
            command = entry.get('command') or []
            if not command or command[0] != 'go' or 'test' not in command:
                continue
            # -count=1 is one token; a bare -count followed by its value is another.
            if ('-v' in command or any(part == '-count' or part.startswith('-count=')
                                       for part in command)):
                continue
            errors.append(f'{cid}: go test without -count=1 can report a cached result: '
                          f'{" ".join(command)}')
        self.assertEqual(errors, [], 'every go gate must ask for a real run')

    def test_the_cache_rule_rejects_a_command_without_count(self):
        # Negative control on the pure shape: a go test command with neither
        # -count nor -v is reported, and adding -count=1 clears it.
        def cached(command):
            return not ('-v' in command or any(part == '-count' or part.startswith('-count=')
                                               for part in command))
        command = ['go', '-C', 'go-core', 'test', './gateway/credential/']
        self.assertTrue(cached(command))
        command.insert(command.index('test') + 1, '-count=1')
        self.assertFalse(cached(command))
        # The split form -count 1 must be accepted too: both spellings mean the same.
        command = ['go', '-C', 'go-core', 'test', '-count', '1', './gateway/credential/']
        self.assertFalse(cached(command))

    def test_go_test_commands_reach_every_declared_test_package(self):
        # The sibling rules above check two things: the file exists, and its test
        # names are selected by -run. Neither looks at whether the command passes
        # that file's package to go test. A -run pattern can name a test perfectly
        # and still never run it, because go test was pointed at a different
        # directory.
        #
        # Found by scanning the registry right after the -run rule landed:
        # gw13.bill declared go-core/gateway/projectbill_test.go and ran only
        # ./cmd/agentisland-core/, so both of its project-billing tests were
        # unreachable while the check reported success. gw15.cache had the same
        # shape for the two config-package tests it had just been taught to name.
        #
        # Only *_test.go counts. A declared testdata fixture or a spec document is
        # not runnable; it is a claim about inputs, not about package scope.
        errors = unreached_packages(self.registry['checks'])
        self.assertEqual(errors, [], 'a command must reach every package it declares tests in')

    def test_the_package_rule_rejects_an_unreached_directory(self):
        # Negative controls: the rule must report the shape that shipped, and it
        # must stay quiet for the shapes that are legitimate.
        #
        # gw13.bill as it shipped: projectbill_test.go declared, command pointed
        # at ./cmd/agentisland-core/ only.
        # Built here rather than read back from the registry: the real entry is
        # now fixed, so it would prove nothing.
        entry = {'command': ['go', '-C', 'go-core', 'test', '-count=1', '-run', '^TestGatewayBill',
                             './cmd/agentisland-core/'],
                 'test_files': ['go-core/gateway/projectbill_test.go']}
        reported = unreached_packages({'fixture.bill': entry})
        self.assertEqual(len(reported), 1)
        self.assertIn('go-core/gateway/projectbill_test.go', reported[0])
        self.assertIn('never passes', reported[0])
        # Fixing the package list must clear it.
        entry['command'].insert(entry['command'].index('./cmd/agentisland-core/'), './gateway/')
        self.assertEqual(unreached_packages({'fixture.bill': entry}), [])
        # A testdata fixture carries no package claim: it may stay unreached.
        entry = {'command': ['go', '-C', 'go-core', 'test', '-count=1', './gateway/'],
                 'test_files': ['go-core/gateway/testdata/routing.json']}
        self.assertEqual(unreached_packages({'fixture.data': entry}), [])
        # ./... reaches everything, so nothing is reported.
        entry = {'command': ['go', '-C', 'go-core', 'test', '-count=1', './...'],
                 'test_files': ['go-core/gateway/projectbill_test.go']}
        self.assertEqual(unreached_packages({'fixture.all': entry}), [])
        # A file outside the module the command runs in is its own error, not a
        # silent skip: the two module roots are not interchangeable.
        entry = {'command': ['go', '-C', 'go-core', 'test', '-count=1', './gateway/'],
                 'test_files': ['go-desktop/internal/engine/health_test.go']}
        reported = unreached_packages({'fixture.modules': entry})
        self.assertEqual(len(reported), 1)
        self.assertIn('outside the module', reported[0])

    def test_the_selection_rule_rejects_the_shape_that_shipped(self):
        # Negative controls for the rule above: it has to reject the exact shape
        # that shipped, and it has to keep accepting the shapes that are correct.
        # Each case mutates a copy of the real registry entry and re-runs the same
        # helper, so a rule that only looks plausible turns green here too.
        # gw02.readbounds as it really shipped: five boundary tests declared, and a
        # command that selected none of them. This is the exact case the rule was
        # written for, so it must be reported.
        entry = json.loads(json.dumps(self.registry['checks']['gw02.readbounds']))
        entry['command'][entry['command'].index('-run') + 1] = '^TestGetJSON'
        reported = unselected_tests({'gw02.readbounds': entry})
        self.assertEqual(len(reported), 1)
        self.assertIn('TestParseModelList', reported[0])
        # A blanket-looking pattern that still misses whole files: it selects
        # something, so the older sibling rule accepts it, and only the strict
        # rule sees the gap.
        # gw03.ingress as it shipped before the fix: two of eighteen selected.
        # The exemption list is dropped here on purpose — the exemption is what
        # lets the real check stay narrow, so the fixture must be the shape with
        # no exemption at all, or it would only prove the exemption works.
        entry = json.loads(json.dumps(self.registry['checks']['gw03.ingress']))
        entry.pop('run_exempt_tests', None)
        entry['command'][entry['command'].index('-run') + 1] = (
            '^(TestStreamAcceptsOneByteUpstreamReads|TestOrdinaryIngressRejectsBodiesBeforeForwarding)$')
        reported = unselected_tests({'gw03.ingress': entry})
        self.assertTrue(reported, 'a pattern that selects one test must not be accepted for a file with more')
        self.assertTrue(any('stream_test.go' in line for line in reported))
        self.assertTrue(any('server_test.go' in line for line in reported))
        # And with the exemption restored, the same entry must pass: the field is
        # consulted, not decorative.
        entry['run_exempt_tests'] = sorted(
            name for line in [REAL_STREAM_NAMES, REAL_SERVER_NAMES] for name in line)
        self.assertEqual(unselected_tests({'gw03.ingress': entry}), [])
        # The accepting direction, on a file whose tests all match one pattern:
        # nothing may be reported.
        names = [line.split('func ')[1].split('(')[0]
                 for line in (ROOT / 'go-core/provider/models_test.go').read_text(encoding='utf-8').splitlines()
                 if line.startswith('func Test') and not line.startswith('func TestMain')]
        self.assertTrue(names)
        entry = {'command': ['go', '-C', 'go-core', 'test', '-count=1', '-run', '^Test', './provider/'],
                 'test_files': ['go-core/provider/models_test.go']}
        self.assertEqual(unselected_tests({'fixture.self': entry}), [])
        # Same file, a pattern narrow enough to miss one: '^TestModel' catches
        # three of four, so the rule must report the fourth. Without this the
        # accepting case above would also pass for a rule that never reports.
        entry['command'][entry['command'].index('-run') + 1] = '^TestModel'
        reported = unselected_tests({'fixture.self': entry})
        self.assertEqual(len(reported), 1)
        self.assertIn('TestReadModelsClassifiesCredentialAndTransportFailures', reported[0])

    def test_package_wide_checks_name_a_package_that_has_tests(self):
        # The sibling rule above covers commands that filter with -run. A command
        # without -run can fail the same way for a different reason: if the package
        # it names loses its last test file, "go test ./pkg/" prints
        # "no test files" and exits 0 — the check keeps reporting success while
        # running nothing.
        #
        # task07.workspace, task10.mcp and task12.tasks are exactly this shape: they
        # declare no test_files and name whole package directories instead. That is
        # legitimate (those packages are the contract), but it is also the shape that
        # silently empties out, so the directory has to still contain a test file.
        errors = []
        for cid, entry in self.registry['checks'].items():
            command = entry.get('command') or []
            if not command or command[0] != 'go' or 'test' not in command:
                continue
            if '-run' in command:
                continue
            # Only arguments that look like package paths carry this claim.
            packages = [part for part in command if part.startswith('./') and part.endswith('/')]
            if not packages:
                continue
            # Resolve the module root from -C, because './x/' is relative to it.
            module_root = ROOT
            if '-C' in command:
                index = command.index('-C')
                if index + 1 < len(command):
                    module_root = ROOT / command[index + 1]
            for package in packages:
                directory = module_root / package
                if not directory.is_dir():
                    errors.append(f'{cid}: package {package} does not exist')
                    continue
                has_test = any(p.name.endswith('_test.go') for p in directory.rglob('*_test.go')) \
                    if directory.is_dir() else False
                if not has_test:
                    errors.append(f'{cid}: package {package} contains no test file')
        self.assertEqual(errors, [])

    def test_every_check_is_reached_by_the_full_verifier(self):
        # A check no invoked profile carries is coverage that never happens.
        # Derive the invoked set from the script itself (comments stripped, since
        # a comment naming a profile is not a run), then require that the union of
        # those profiles covers every registered check. Stating a subset rule here
        # instead would let a profile be skipped as "covered" by itself.
        verifier = (ROOT / "scripts/verify-framework.sh").read_text(encoding="utf-8")
        code = "\n".join(line for line in verifier.splitlines()
                         if not line.lstrip().startswith("#"))
        invoked = set(re.findall(r"run_profile\s+\"?([A-Za-z_][\w-]*)\"?", code))
        # Only the external-prerequisite loop lists profiles; the meta-suite loop
        # lists test scripts and must not be read as profile names.
        for group in re.findall(r"for p in ([^;]+?);\s*do", code):
            invoked.update(group.split())
        self.assertTrue(invoked, "verifier invokes no profile at all")
        reached = set()
        for name in invoked:
            self.assertIn(name, self.registry['profiles'], f"unknown profile invoked: {name}")
            reached |= set(self.registry['profiles'][name])
        missing = sorted(set(self.registry['checks']) - reached)
        self.assertEqual(missing, [], f"the unified verifier never reaches: {missing}")

    def test_declared_counterexamples_are_well_formed(self):
        # A check may claim "proven able to fail" only with a real, runnable
        # counterexample; a malformed or runner-invoking one is not evidence.
        declared = [cid for cid, entry in self.registry['checks'].items()
                    if 'discriminating_by' in entry]
        self.assertTrue(declared, "no check declares a counterexample")
        for cid in declared:
            with self.subTest(check=cid):
                counter = self.registry['checks'][cid]['discriminating_by']
                self.assertTrue(counter['reason'].strip())
                script = ROOT / counter['command'][1]
                self.assertTrue(script.is_file(), f"missing counterexample script: {script}")
                if '--ablation-experiments' in counter['command']:
                    self.assertIn('ablation_experiments', script.read_text(encoding='utf-8'))

    def test_declared_counterexamples_actually_prove_the_check_can_fail(self):
        # Grepping the script for a keyword proves the experiment exists, not that it
        # discriminates. This local regression supplements the isolated break-* gates;
        # those remain the authority for strict protocol and process containment.
        declared = [cid for cid, entry in self.registry['checks'].items()
                    if 'discriminating_by' in entry]
        self.assertTrue(declared, "no check declares a counterexample")
        for cid in sorted(declared):
            with self.subTest(check=cid):
                command = list(self.registry['checks'][cid]['discriminating_by']['command'])
                command[0] = sys.executable
                result = subprocess.run(command, cwd=ROOT, capture_output=True, text=True, timeout=600)
                self.assertEqual(result.returncode, 0,
                                 f'{cid} 反例命令执行失败: {result.stderr[-400:]}')
                payload = json.loads(result.stdout)
                experiments = payload.get('experiments') or []
                self.assertTrue(experiments, f'{cid} 反例没有产出任何实验')
                for experiment in experiments:
                    self.assertTrue(
                        experiment.get('mutant_false_green'),
                        f'{cid} 的消融实验没有证明「去掉该能力就会假绿」: {experiment}')

    def test_a_malformed_counterexample_is_rejected(self):
        for mutate in (lambda c: c.update(command=[]),
                       lambda c: c.update(reason=''),
                       lambda c: c.update(extra='x'),
                       lambda c: c.pop('reason')):
            registry = json.loads(json.dumps(self.registry))
            counter = registry['checks']['automation.snapshot']['discriminating_by']
            mutate(counter)
            with self.assertRaises(pipeline.PipelineError):
                pipeline.validate_registry(registry)

    def test_matrix_layer_column_is_validated_not_duplicated(self):
        """BUG-001：层列是唯一声明处，因此它自己要能被校验。"""
        import tempfile
        registry = {'gates': {'L0': {}, 'L1': {}, 'L4': {}},
                    'requirements': {'GW-01': {}, 'NOT-06': {}}}
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / 'docs/spec').mkdir(parents=True)
            matrix = root / 'docs/spec/需求测试矩阵.md'
            matrix.write_text(
                '| 需求ID | 主要资产 | 场景 | 层 |\n| --- | --- | --- | --- |\n'
                '| GW-01 | x | y | L1/4 |\n| NOT-06 | x | y | L0/1 |\n', encoding='utf-8')
            self.assertEqual(audit_matrix_layers(registry, root), [])
            # 未知层 token
            matrix.write_text(matrix.read_text(encoding='utf-8').replace('L1/4', 'L1/9'),
                              encoding='utf-8')
            self.assertTrue(any('未知测试层' in e for e in audit_matrix_layers(registry, root)))
            # 需求缺失
            matrix.write_text('| 需求ID | 主要资产 | 场景 | 层 |\n| --- | --- | --- | --- |\n'
                              '| GW-01 | x | y | L1 |\n', encoding='utf-8')
            self.assertTrue(any('NOT-06' in e for e in audit_matrix_layers(registry, root)))
            # 未知需求
            matrix.write_text('| 需求ID | 主要资产 | 场景 | 层 |\n| --- | --- | --- | --- |\n'
                              '| GW-01 | x | y | L1 |\n| NOT-06 | x | y | L1 |\n'
                              '| TASK-99 | x | y | L1 |\n', encoding='utf-8')
            self.assertTrue(any('TASK-99' in e for e in audit_matrix_layers(registry, root)))

    def test_all_assets_requirements_and_profiles_are_connected(self):
        self.assertEqual(audit(self.registry, self.discovered), [])

    def test_a_matrix_mapping_that_drops_a_check_is_rejected(self):
        registry = json.loads(json.dumps(self.registry))
        registry['checks']['orphan.check'] = {'command': ['python3', '-c', 'pass'],
                                              'host_os': [HOST_OS]}
        registry['profiles']['ci'].append('orphan.check')
        errors = audit(registry, self.discovered)
        self.assertIn('registry check absent from the matrix mapping: orphan.check', errors)

    def test_a_matrix_mapping_that_hides_a_planned_requirement_is_rejected(self):
        registry = json.loads(json.dumps(self.registry))
        registry['requirements']['PLANNED-99'] = {'checks': [], 'status': 'planned'}
        errors = audit(registry, self.discovered)
        self.assertIn('planned requirement absent from the matrix mapping: PLANNED-99', errors)

    def test_real_new_files_in_all_scanned_layers_are_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name, text in [('scripts/test-fixture.py', ''), ('scripts/nested/test-fixture.mjs', ''),
                               ('go-core/gateway/new_module_test.go', 'package gateway\n'),
                               ('go-desktop/internal/uiassets/new_test.go', 'package uiassets\n')]:
                path = root / name
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(text)
            discovered = discover(root)
            self.assertEqual(len(discovered), 4)
            errors = audit(self.registry, discovered, root)
            for name in discovered:
                self.assertIn(f'unregistered test: {name}', errors)

    def test_a_deleted_registered_file_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            errors = audit(self.registry, set(), Path(directory))
            self.assertIn('missing test: scripts/test-tasks.mjs', errors)

    def test_one_test_file_cannot_back_two_check_ids(self):
        registry = json.loads(json.dumps(self.registry))
        registry['checks']['duplicate.alias'] = {
            'command': ['python3', 'scripts/test-tasks.mjs'],
            'host_os': ['darwin'], 'test_files': ['scripts/test-tasks.mjs'],
        }
        registry['profiles']['ci'].append('duplicate.alias')
        errors = audit(registry, self.discovered)
        self.assertIn('duplicate check ids for scripts/test-tasks.mjs: duplicate.alias, task01.tasks',
                      errors)

    def test_a_coverage_note_cannot_cite_a_missing_source_file(self):
        registry = json.loads(json.dumps(self.registry))
        registry['requirements']['SUP-02']['coverage_note'] = 'partial — see deleted_module.go'
        errors = audit(registry, self.discovered)
        self.assertIn('SUP-02 coverage note references missing source: deleted_module.go', errors)

    def test_a_deleted_shell_variant_is_rejected(self):
        registry = json.loads(json.dumps(self.registry))
        for entry in registry['checks'].values():
            entry.pop('command_env', None)
        self.assertIn('required shell variant missing', audit(registry, self.discovered))

    def test_each_shell_variant_is_required_individually(self):
        for cid in ('shell.workbench', 'sup05.deeplink.workbench', 'sup05.deeplink.cold'):
            with self.subTest(cid=cid):
                registry = json.loads(json.dumps(self.registry))
                registry['profiles']['ci'].remove(cid)
                self.assertIn('required shell variant missing', audit(registry, self.discovered))

    def test_no_profile_survives_its_missing_driver(self):
        # Profile entry points must exist so the verifier can run them.
        for name, driver in (('native', 'scripts/native-gates-vm.py'),
                             ('soak', 'scripts/native-gates-vm.py'),
                             ('package', 'scripts/package-app.sh'),
                             ('release', 'scripts/release.sh')):
            with self.subTest(profile=name):
                if name in self.registry['profiles']:
                    self.assertTrue((ROOT / driver).is_file(),
                                    f'{name} profile 的驱动脚本 {driver} 已不存在')

    def test_browser_checks_cannot_bypass_the_pinned_runtime(self):
        registry = json.loads(json.dumps(self.registry))
        registry['checks']['task01.detailnav']['command'][1] = 'scripts/test-task-detail-navigation.mjs'
        self.assertIn('browser check bypasses the pinned runtime: task01.detailnav', audit(registry, self.discovered))

    def test_opt_in_probes_cannot_silently_enter_ci(self):
        registry = json.loads(json.dumps(self.registry))
        registry['profiles']['ci'].append('task04.claudeplanclient')
        self.assertIn('opt-in check must stay out of ci: task04.claudeplanclient',
                      audit(registry, self.discovered))

    def test_unresolved_bug_count_is_not_the_bug_array_length(self):
        # The status generator used to print len(open_bugs) as "open_bugs", which
        # read as "31 unresolved bugs" while only two were open. A number that
        # names the wrong quantity misleads every reader who trusts the summary
        # line instead of the table.
        registry = json.loads(json.dumps(self.registry))
        bugs = registry.get('open_bugs', [])
        self.assertTrue(bugs, 'no bugs recorded; this guard has nothing to protect')
        unresolved = [bug for bug in bugs if bug.get('status') == 'open']
        self.assertTrue(unresolved, 'no open bug left; keep the guard and the fixture apart')
        self.assertLess(len(unresolved), len(bugs),
                        'the fixture must contain a closed bug too, or the two counts would agree by accident')
        generator = (ROOT / 'scripts/automation/render-status.py').read_text(encoding='utf-8')
        self.assertIn('bugs_unresolved=', generator,
                      'the summary must name the unresolved count explicitly')
        self.assertNotIn('open_bugs={len(', generator,
                         'the array length must not be printed as the unresolved count')
        self.assertIn("bug.get('status') == 'open'", generator,
                      'the unresolved count must be derived from status, not from presence')

    def test_the_dead_requirement_mapping_cannot_come_back(self):
        # `maps_to_requirement` duplicated `requirements[].checks` and nothing read it.
        # A check can serve several requirements, so the copy kept only the first and
        # drifted. Deleting it is not enough — prove the ban actually fires.
        registry = json.loads(json.dumps(self.registry))
        registry['checks']['go.core']['maps_to_requirement'] = ['SEC-01']
        errors = audit(registry, self.discovered)
        self.assertTrue(
            any('maps_to_requirement' in error and 'go.core' in error for error in errors),
            f'规则没抓住死字段复活，实际错误列表: {errors}')

    def test_an_audit_ref_cannot_point_at_a_document_that_is_gone(self):
        # Nothing executes audit_ref, so a deleted document leaves a reference that
        # still reads as valid. That is worse than no reference: it is trusted
        # without ever being checked.
        registry = json.loads(json.dumps(self.registry))
        with_ref = [rid for rid, entry in registry['requirements'].items() if entry.get('audit_ref')]
        self.assertTrue(with_ref, '没有任何 requirement 带 audit_ref，这条守护没有可保护的对象')
        registry['requirements'][with_ref[0]]['audit_ref'] = 'docs/已被删除的盘点.md'
        errors = audit(registry, self.discovered)
        self.assertTrue(
            any('audit_ref references missing document' in error for error in errors),
            f'规则没抓住死链接，实际错误列表: {errors}')

    def test_ci_prerequisites_must_be_installed_by_the_workflow_that_runs_ci(self):
        # ci declares an npm prerequisite; the workflow must install it. Otherwise the
        # registry keeps claiming its own dependency is met while the browser checks
        # fail at runtime — somewhere else, later.
        registry = json.loads(json.dumps(self.registry))
        needs_npm = [cid for cid in registry['profiles']['ci']
                     if 'npm' in (registry['checks'][cid].get('external_requirement') or '')]
        self.assertTrue(needs_npm, 'ci 里没有声明 npm 前提的检查，这条守护没有可保护的对象')
        original = (ROOT / '.github/workflows/build.yml').read_text(encoding='utf-8')
        install = '          npm ci\n'
        browser = '          npx --no-install playwright install chromium\n'
        variants = {
            'removed': original.replace(install, '', 1),
            'comment_only': original.replace(install, '          # npm ci\n', 1),
            'dry_run': original.replace(install, '          npm ci --dry-run\n', 1),
            'wrong_job': original.replace(install, '', 1) + '\n      - run: npm ci\n',
            'after_ci': original.replace(install, '', 1).replace(
                '      - name: 安装固定版本的 Tauri 打包工具',
                '      - run: npm ci\n      - name: 安装固定版本的 Tauri 打包工具', 1),
            'missing_browser': original.replace(browser, '', 1),
            'shell_condition': original.replace(
                install, '          if false; then\n' + install + '          fi\n', 1),
            'heredoc': original.replace(
                install, "          cat <<'UNUSED'\n" + install + '          UNUSED\n', 1),
            'conditional_install': original.replace(
                '      - name: 安装锁定的浏览器运行时',
                '      - if: ${{ false }}\n        name: 安装锁定的浏览器运行时', 1),
        }
        # Exercise the real audit on disposable files. The source workflow must never
        # be a mutation fixture: parallel source.integrity checks observe those writes.
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            workflow = root / '.github/workflows/build.yml'
            workflow.parent.mkdir(parents=True)
            workflow.write_text(original, encoding='utf-8')
            self.assertFalse([e for e in audit(registry, set(), root)
                              if 'CI prerequisite' in e])
            for name, text in variants.items():
                with self.subTest(variant=name):
                    self.assertNotEqual(text, original, 'mutation did not apply')
                    workflow.write_text(text, encoding='utf-8')
                    errors = audit(registry, set(), root)
                    self.assertTrue(any('CI prerequisite' in e for e in errors),
                                    [e for e in errors if 'CI prerequisite' in e])
            workflow.unlink()
            self.assertIn('CI prerequisite: workflow is missing', audit(registry, set(), root))
        self.assertEqual((ROOT / '.github/workflows/build.yml').read_text(encoding='utf-8'),
                         original)


    def test_windows_hook_proof_requires_a_native_and_required_workflow_step(self):
        prefix = 'jobs:\n  windows:\n    runs-on: windows-latest\n    steps:\n'
        setup = "      - uses: actions/setup-python@v5\n        with:\n          python-version: '3.12'\n"
        proof = '      - run: python scripts/automation/windows_hook.py\n'
        core = '      - run: ' + shlex.join(self.registry['checks']['go.core']['command']) + '\n'
        self.assertEqual(audit_windows_hook_proof(self.registry, workflow_jobs(prefix + setup + proof + core)), [])
        missing_step = 'Windows hook proof: missing required registered command in the Windows job'
        missing_setup = 'Windows hook proof: missing earlier Python setup'
        variants = {
            'removed': (prefix + setup, missing_step),
            'wrong_job': (prefix + setup + '  macos:\n    steps:\n' + setup + proof, missing_step),
            'different_command': (prefix + setup + proof.replace('python ', 'python3 '), missing_step),
            'conditional': (prefix + setup + proof + '        if: false\n', missing_step),
            'optional': (prefix + setup + proof + '        continue-on-error: true\n', missing_step),
            'late_python': (prefix + proof + setup, missing_setup),
            'after_core_suite': (prefix + setup + core + proof,
                                 'Windows hook proof: must run before the Windows core suite'),
            'conditional_python': (prefix + setup + '        if: false\n' + proof, missing_setup),
            'wrong_runner': (prefix.replace('windows-latest', 'ubuntu-latest') + setup + proof,
                             'Windows hook proof: missing unconditional Windows runner'),
        }
        for name, (workflow, expected) in variants.items():
            with self.subTest(variant=name):
                self.assertEqual(audit_windows_hook_proof(self.registry, workflow_jobs(workflow)), [expected])


class RegistrySizeTests(unittest.TestCase):
    """The registry is read by tools with a hard byte ceiling.

    break_check.py refuses a snapshot whose registry exceeds 1 MiB (it is the
    only reader that caps it, and it must: an oversized registry would blow up
    the snapshot). Hitting that ceiling shows up as `invalid_registry` — a
    failure that says nothing about why. 2026-12-10 the file stood at 744 KB,
    so this test holds a line well below the ceiling and reports the number.
    """

    LIMIT = 900 * 1024

    def test_registry_stays_under_the_reader_ceiling(self):
        path = ROOT / "scripts/automation/registry.json"
        size = path.stat().st_size
        with self.subTest(size=size):
            self.assertLess(
                size, self.LIMIT,
                f"registry.json is {size} bytes; break_check.py refuses anything over 1048576. "
                "Trim prose in a check's `source` rather than raising the ceiling — the ceiling "
                "exists to keep one oversized entry out of every snapshot.",
            )


if __name__ == '__main__':
    unittest.main()

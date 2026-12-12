import json, subprocess, tempfile, sys
from pathlib import Path

# Resolved, not raw cwd: the overlay below keys on this path, and go's -overlay
# silently ignores an entry whose key does not match the file it compiles. Running
# the scanner from a symlinked directory (or through a bind-mount) would then report
# every mutation as "unguarded" -- a false claim about a test, not about the code.
ROOT = Path.cwd().resolve()
# 每个变异：标签、目标文件、被替换的源码片段、替换成什么。
# 判据是「该包的测试是否变红」：绿 = 这段代码没有被任何断言守着。
CANDIDATES = json.loads(sys.argv[1]) if len(sys.argv) > 1 else []

for spec in CANDIDATES:
    label, rel, pkg = spec['label'], spec['file'], spec['package']
    src = ROOT / rel
    text = src.read_text(encoding='utf-8')
    if text.count(spec['old']) != 1:
        print(json.dumps({'id': label, 'error': 'anchor must match exactly once'}))
        continue
    with tempfile.TemporaryDirectory(dir=ROOT / '.scratch') as directory:
        mutated = Path(directory) / 'mutant.go'
        mutated.write_text(text.replace(spec['old'], spec['new'], 1), encoding='utf-8')
        overlay = Path(directory) / 'overlay.json'
        overlay.write_text(json.dumps({'Replace': {str(src): str(mutated)}}), encoding='utf-8')
        run = subprocess.run(['go', '-C', 'go-core', 'test', '-overlay', str(overlay),
                              '-count=1', pkg], capture_output=True, text=True, timeout=300)
    # "Guarded" may only be false when the mutant actually compiled. An overlay entry
    # whose key does not match the compiled file is ignored without complaint, and a
    # mutant that fails to build fails the test run for a reason that has nothing to
    # do with a missing assertion. Both would otherwise read as "this code is
    # unguarded" -- a claim about the tests that the evidence does not support.
    failed_to_build = 'build failed' in (run.stdout + run.stderr)
    print(json.dumps({'id': label, 'guarded': run.returncode != 0 and not failed_to_build,
                      'returncode': run.returncode,
                      'build_failed': failed_to_build}, ensure_ascii=False))
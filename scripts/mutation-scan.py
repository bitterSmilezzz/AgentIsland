import json, subprocess, tempfile, sys
from pathlib import Path

ROOT = Path.cwd()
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
    print(json.dumps({'id': label, 'guarded': run.returncode != 0,
                      'returncode': run.returncode}, ensure_ascii=False))
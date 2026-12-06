import json, subprocess, sys, tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]

# 一组已知的合成变异，用来证明本脚本能区分「被守住」与「没被守住」。
# 这两条都必须得到 guarded: true；若哪条变 false，说明脚本自己失效了。
SELFTEST = [
    {'label': 'wildcard_branch_removed', 'file': 'go-core/gateway/token.go',
     'package': './gateway/',
     'old': 'if allowed == "*" || allowed == model {', 'new': 'if allowed == model {'},
    {'label': 'first_rule_break_removed', 'file': 'go-core/gateway/conditions.go',
     'package': './gateway/',
     'old': '\t\t\ttarget, source = rule.Target, "rule:"+rule.Name\n\t\t\tmatched = true\n\t\t\tbreak',
     'new': '\t\t\ttarget, source = rule.Target, "rule:"+rule.Name\n\t\t\tmatched = true'},
]


def guarded(spec):
    src = ROOT / spec['file']
    text = src.read_text(encoding='utf-8')
    if text.count(spec['old']) != 1:
        return None
    with tempfile.TemporaryDirectory(dir=ROOT / '.scratch') as directory:
        mutated = Path(directory) / 'mutant.go'
        mutated.write_text(text.replace(spec['old'], spec['new'], 1), encoding='utf-8')
        overlay = Path(directory) / 'overlay.json'
        overlay.write_text(json.dumps({'Replace': {str(src): str(mutated)}}), encoding='utf-8')
        run = subprocess.run(['go', '-C', 'go-core', 'test', '-overlay', str(overlay),
                              '-count=1', spec['package']], capture_output=True,
                             text=True, timeout=600)
    return run.returncode != 0


def main() -> int:
    results = []
    for spec in SELFTEST:
        state = guarded(spec)
        results.append((spec['label'], state))
        print(f"{spec['label']}: {'guarded' if state else 'UNGUARDED' if state is False else 'anchor moved'}")
    if any(state is not True for _, state in results):
        print('自检未通过：这两处变异都有对应用例，出现 unguarded 说明脚本失效')
        return 1
    print(f"变异扫描自检通过：{len(results)} 处已知被守住的变异都被检出")
    return 0


if __name__ == '__main__':
    sys.exit(main())
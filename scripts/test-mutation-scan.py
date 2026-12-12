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
    """Return 'guarded' | 'unguarded' | 'anchor' | 'unbuildable'.

    The last two are not verdicts about an assertion: an anchor that no longer
    matches, and a mutant that does not compile, both fail the run for reasons the
    tests cannot be blamed for. Keeping them apart is what stops "the mutation never
    landed" from being read as "the code is unguarded".
    """
    src = ROOT / spec['file']
    text = src.read_text(encoding='utf-8')
    if text.count(spec['old']) != 1:
        return 'anchor'
    with tempfile.TemporaryDirectory(dir=ROOT / '.scratch') as directory:
        mutated = Path(directory) / 'mutant.go'
        mutated.write_text(text.replace(spec['old'], spec['new'], 1), encoding='utf-8')
        overlay = Path(directory) / 'overlay.json'
        overlay.write_text(json.dumps({'Replace': {str(src): str(mutated)}}), encoding='utf-8')
        run = subprocess.run(['go', '-C', 'go-core', 'test', '-overlay', str(overlay),
                              '-count=1', spec['package']], capture_output=True,
                             text=True, timeout=600)
    if 'build failed' in (run.stdout + run.stderr):
        # A mutant that does not compile fails the run for a reason unrelated to the
        # assertions under test; counting it as "guarded" would credit a test with
        # evidence it never produced.
        return 'unbuildable'
    return 'guarded' if run.returncode != 0 else 'unguarded'


def main() -> int:
    results = []
    for spec in SELFTEST:
        state = guarded(spec)
        results.append((spec['label'], state))
        print(f"{spec['label']}: {state}")
    if any(state != 'guarded' for _, state in results):
        print('自检未通过：这两处变异都有对应用例，出现 unguarded 说明脚本失效')
        return 1

    # A mutant that does not compile fails the test run for a reason that has nothing
    # to do with an assertion. Reporting that as "unguarded" would credit a test with
    # evidence it never produced -- and it is exactly the shape of the overlay trap:
    # an entry go ignores silently, or a mutation written into a spot that breaks the
    # build. Neither of the two mutants above can observe this branch, because both of
    # them compile, so the branch needs its own case.
    # The target must live in the module under test: an overlay entry for a file
    # outside go-core is ignored, so a mutation there proves nothing about the
    # scanner's error handling.
    broken = {'label': 'mutant_does_not_compile', 'file': 'go-core/managedrun/historylock.go',
              'package': './managedrun/',
              'old': '	gate.Lock()', 'new': '	gate.Lock('}
    state = guarded(broken)
    print(f"{broken['label']}: {state}")
    if state != 'unbuildable':
        print('自检未通过：编译失败的变异必须报为不可观测，而不是 guarded/unguarded')
        return 1
    print('变异扫描自检通过：含「编译失败不算证据」这一支')
    print(f"变异扫描自检通过：{len(results)} 处已知被守住的变异都被检出")
    return 0


if __name__ == '__main__':
    sys.exit(main())
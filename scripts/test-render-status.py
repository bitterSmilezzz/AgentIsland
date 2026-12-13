import importlib.util
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location('render_status', ROOT / 'scripts' / 'automation' / 'render-status.py')
render_status = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(render_status)


def check(entry, want):
    got = render_status.declared_status(entry)
    assert got == want, f'declared_status({entry}) = {got!r}, want {want!r}'


# The requirement status table is what every handoff reads first: "how much is done".
# Its vocabulary is decided by one pure function, and that function had no direct
# case. Deleting the `if not checks: return planned` branch and regenerating the
# document kept the entire ci profile green -- 313 checks, all passing -- because the
# gate only compares the document against the generator, and both had moved together.
#
# These assertions are about the rule itself, not about the document: which of the
# three answers an entry gets.

# No checks means not started, regardless of what the note claims.
check({'checks': [], 'coverage_note': 'planned — 尚未实现'}, 'planned')
check({'checks': []}, 'planned')
check({'checks': [], 'coverage_note': 'done — 声称做完了'}, 'planned')

# Checks plus a done marker means done.
check({'checks': ['a'], 'coverage_note': 'done — 全部覆盖'}, 'done')
check({'checks': ['a'], 'coverage_note': 'done - ascii hyphen'}, 'done')
check({'checks': ['a'], 'coverage_note': '  done — 前导空白也要认'}, 'done')

# Checks without a done marker means partial -- including a note that names a gap,
# and including a note in a language other than the three markers.
check({'checks': ['a'], 'coverage_note': 'partial — 还缺三格'}, 'partial')
check({'checks': ['a'], 'coverage_note': 'no marker at all'}, 'partial')
check({'checks': ['a']}, 'partial')
check({'checks': ['a'], 'coverage_note': 'doneish — 前缀不等于 done'}, 'partial')
check({'checks': ['a'], 'coverage_note': 'DONE — 大小写不是 done'}, 'partial')

# The marker must be a prefix, not a substring: a note that mentions "done" later
# is still partial.
check({'checks': ['a'], 'coverage_note': '缺口：见 done — 一节'}, 'partial')

# And the three labels the table prints are exactly these three.
assert set(render_status.STATUS_LABEL) == {'done', 'partial', 'planned'}, render_status.STATUS_LABEL

print('declared_status: 12 个判定 + 词表校验通过')

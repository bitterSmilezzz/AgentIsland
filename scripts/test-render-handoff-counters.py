import importlib.util
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location('handoff', ROOT / 'scripts' / 'automation' / 'render-handoff-counters.py')
handoff = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(handoff)


def registry(requirements, checks, profiles, bugs):
    return {
        'requirements': requirements,
        'checks': {name: {} for name in checks},
        'profiles': profiles,
        'open_bugs': bugs,
    }


# The three-minute table is the first thing a new agent reads. Its counts are pure
# functions of the registry, and the gate only compares the document against the
# generator -- so a wrong count is invisible as long as both move together. Two
# mutations proved that: counting every bug as unresolved, and counting none, both
# left the entire ci profile green after a --write.

# Unresolved means "not closed and not resolved". Both settled words count.
# The requirement count and the check count are DIFFERENT on purpose: a fixture
# where both happened to be 3 could not tell `len(requirements)` from
# `len(checks)`, and swapping one for the other is exactly the mistake a
# generator like this makes.
data = registry(
    {'R1': {'status': 'done'}, 'R2': {'status': 'partial'}, 'R3': {'status': 'planned'}},
    ['c1', 'c2', 'c3', 'c4', 'c5'],
    {'ci': ['c1', 'c2'], 'fast': ['c1']},
    [
        {'id': 'BUG-1', 'title': 'closed one', 'status': 'closed'},
        {'id': 'BUG-2', 'title': 'open one', 'status': 'open'},
        {'id': 'BUG-3', 'title': 'resolved one', 'status': 'resolved'},
        {'id': 'BUG-4', 'title': 'another open', 'status': 'open'},
    ],
)
text = handoff.rows(data)

# Requirement buckets: 1 done, 1 partial, 1 planned, 3 total.
assert '3 条，已完成 1、部分完成 1、未开始 1' in text, ('需求桶不对（总数或 done/partial/planned 分桶）：' + text)
# Check and profile counts.
assert '5 条。`fast` 1、`ci` 2' in text, ('检查项数或 profile 计数不对：' + text)
# Bug counts: 4 registered, 2 unresolved -- and the settled two must not appear
# by id in the unresolved list.
assert '共 4 条登记，未修 2 条' in text, ('未修 bug 计数不对（closed 与 resolved 都不能算未修）：' + text)
assert 'BUG-2' in text and 'BUG-4' in text, text
assert 'BUG-1（' not in text and 'BUG-3（' not in text, text

# The block is bounded by its markers, so regeneration can replace it and the gate
# can find it.
assert text.startswith(handoff.BEGIN), text[:40]
assert text.rstrip().endswith(handoff.END), text[-40:]

# An empty registry still renders: zero everywhere, and no dangling separator in
# the unresolved list.
empty = handoff.rows(registry({}, [], {}, []))
assert '0 条，已完成 0、部分完成 0、未开始 0' in empty, empty
assert '共 0 条登记，未修 0 条：。' in empty, empty

# short_reason wins over the truncated title: the reason is written for a human,
# the title cut is a fallback for bugs recorded before that field existed.
with_reason = handoff.rows(registry(
    {'R1': {'status': 'done'}},
    ['c1'],
    {'ci': ['c1']},
    [{'id': 'BUG-9', 'title': 'a very long title that would otherwise be truncated…',
      'status': 'open', 'short_reason': '根因未定位'}],
))
assert 'BUG-9（根因未定位）' in with_reason, with_reason
assert '……' not in with_reason, with_reason

print('render-handoff-counters: 需求桶、检查项、未修 bug、空表与 short_reason 6 组断言通过')

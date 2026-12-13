import importlib.util
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location('render_matrix', ROOT / 'scripts' / 'automation' / 'render-matrix.py')
render_matrix = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(render_matrix)

REGISTRY = {
    # Deliberately not alphabetical: the renderer sorts the profile names, and a
    # fixture that listed them in order could not tell sorting from insertion.
    'profiles': {
        'package': [],
        'fast': ['beta'],
        'ci': ['alpha', 'beta'],
    },
    'requirements': {
        'REQ-A': {'checks': ['alpha', 'beta']},
        'REQ-B': {'checks': []},
    },
    'checks': {'alpha': {}, 'beta': {}, 'gamma': {}},
}

out = render_matrix.render(REGISTRY)
lines = [line for line in out.splitlines() if line.startswith('|')]


def row(predicate):
    hits = [line for line in lines if predicate in line]
    assert len(hits) == 1, f'expected one row mentioning {predicate!r}, got {hits}'
    return hits[0]


# The profile column answers "where does this check actually run". The matrix is the
# only place a reader can find that out, and getting it wrong in the optimistic
# direction claims a check runs where it never does. Deleting the profile lookup
# entirely and regenerating the document kept the whole ci profile green: the gate
# only compares the document against the generator, and both had moved together.

alpha = row('`alpha`')
assert 'ci' in alpha, alpha
assert 'fast' not in alpha, alpha

beta = row('`beta`')
assert 'ci' in beta and 'fast' in beta, beta
# The columns are sorted, so the two profiles always render in the same order.
assert beta.index('ci') < beta.index('fast'), beta

gamma = row('`gamma`')
# A check in no profile renders as an em dash, not as an empty cell: an empty
# cell reads as "forgot to fill in", and this one is a fact.
assert gamma.rstrip().endswith('| — |'), gamma

# A requirement with no checks is listed as planned exactly once, not once per
# (absent) check.
planned = row('REQ-B')
assert 'planned' in planned and '—' in planned, planned

# A check attached to no requirement still appears: it executes, so hiding it
# would make the table disagree with the registry.
assert '（未挂需求）' in gamma, gamma

# And the block is bounded by its markers, so regeneration can replace it.
assert out.startswith(render_matrix.BEGIN), out[:60]
assert out.rstrip().endswith(render_matrix.END), out[-60:]

print('render-matrix: 映射、profile 归属、未挂需求与块边界 6 组断言通过')

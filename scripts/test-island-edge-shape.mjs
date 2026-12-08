import assert from 'node:assert/strict';

const noop = () => {};
const mk = () => ({
  style: {}, dataset: {}, innerHTML: '', children: [], scrollTop: 0,
  classList: { contains: () => false, add: noop, remove: noop, toggle: noop },
  setAttribute: noop, removeAttribute: noop, addEventListener: noop,
  appendChild: noop, querySelectorAll: () => [],
  querySelector: selector => ['button', 'input', '[role=listbox]'].includes(selector) ? mk() : null,
  getBoundingClientRect: () => ({ width: 0, height: 0 }), focus: noop, remove: noop,
});
const root = mk(), sidebarBody = mk();
root.querySelector = selector => selector === '.sb-body' ? sidebarBody : null;
globalThis.document = {
  documentElement: mk(), body: mk(), getElementById: () => root, createElement: mk,
  querySelector: () => null, querySelectorAll: () => [], addEventListener: noop,
  createTextNode: mk,
};
globalThis.window = { innerWidth: 1120, innerHeight: 760, devicePixelRatio: 1 };
globalThis.location = { search: '?shell=workbench' };
globalThis.addEventListener = noop;
globalThis.removeEventListener = noop;
globalThis.matchMedia = () => ({ matches: false, addEventListener: noop, removeEventListener: noop });
globalThis.requestAnimationFrame = f => setTimeout(f, 0);
globalThis.cancelAnimationFrame = clearTimeout;
globalThis.localStorage = { getItem: () => null, setItem: noop, removeItem: noop };
globalThis.getComputedStyle = () => ({});
globalThis.innerWidth = 1120; globalThis.innerHeight = 760;
Object.defineProperty(globalThis, 'navigator', { value: { clipboard: {} }, configurable: true });
window.__TAURI__ = {
  core: { invoke: async command => {
    if (command === 'get_settings') return { dock_edge: 'top', appearance: 'light' };
    if (command === 'get_boot_args') return {};
    if (command === 'drain_navigation') return [];
    if (command === 'window_is_visible') return true;
    return null;
  } },
  event: { listen: async () => noop },
};

try {
  const { notchPathD } = await import('../app/ui/js/views.js');

  // The island hugs one screen edge at a time and its outline mirrors per edge:
  // two small concave corners face the screen so the card reads as part of the
  // bezel, two large convex corners sit inside. That function is pure — (w, h,
  // edge) in, a path out — yet it had no assertion, and a wrong mirror is
  // invisible to review because CSS rounding covers the difference.
  //
  // The invariants below are read off the implementation: every edge spends
  // exactly two arcs at the small radius (10) and two at the large one (18),
  // ordered small, large, large, small.
  const arcsOf = path => [...path.matchAll(/A (-?[0-9.]+) (-?[0-9.]+) 0 0 ([01])/g)];
  for (const edge of ['top', 'bottom', 'left', 'right', 'unknown']) {
    const outline = notchPathD(320, 120, edge);
    assert.ok(outline.startsWith('M ') && outline.endsWith('Z'), edge + ': a closed path');
    const arcs = arcsOf(outline);
    assert.equal(arcs.length, 4, edge + ': four corners');
    for (const arc of arcs) {
      assert.equal(arc[1], arc[2], edge + ': every corner arc is circular');
      assert.ok(['10', '18'].includes(arc[1]), edge + ': radius outside the shared metrics: ' + arc[1]);
    }
    assert.deepEqual(arcs.map(arc => arc[1]), ['10', '18', '18', '10'],
      edge + ': two small and two large corners, small ones first');
    assert.ok(outline.includes('320') || outline.includes('100'), edge + ': the requested width reaches the path');
  }

  // Horizontal edges alternate sweep (two concave, two convex). Vertical edges
  // keep one direction throughout and bend opposite ways to each other.
  for (const edge of ['top', 'bottom']) {
    const sweeps = arcsOf(notchPathD(320, 120, edge)).map(arc => arc[3]);
    assert.equal(sweeps.filter(s => s === '1').length, 2, edge + ': two concave corners');
    assert.equal(sweeps.filter(s => s === '0').length, 2, edge + ': two convex corners');
  }
  const leftSweeps = arcsOf(notchPathD(320, 120, 'left')).map(arc => arc[3]);
  const rightSweeps = arcsOf(notchPathD(320, 120, 'right')).map(arc => arc[3]);
  assert.equal(new Set(leftSweeps).size, 1, 'left: one sweep direction');
  assert.equal(new Set(rightSweeps).size, 1, 'right: one sweep direction');
  assert.notDeepEqual(leftSweeps, rightSweeps, 'left and right must bend opposite ways');

  // Four edges, four outlines: a shared path would round the corners onto the
  // wrong side on three of them.
  const shapes = ['top', 'bottom', 'left', 'right'].map(edge => notchPathD(320, 120, edge));
  assert.equal(new Set(shapes).size, 4, 'four edges need four distinct outlines');
  assert.equal(notchPathD(320, 120, 'unknown'), notchPathD(320, 120, 'left'),
    'a missing edge falls back to the left outline rather than returning nothing');
  console.log('PASS: every island edge keeps two small and two large mirrored corners');
  process.exit(0);
} catch (error) {
  console.error(error);
  process.exit(1);
}

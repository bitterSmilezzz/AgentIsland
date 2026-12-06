import assert from 'node:assert/strict';
import { gatewayObservationHtml, bindGatewayObservation } from '../app/ui/js/gateway-observation.js';

// gateway-observation.js renders the read-only gateway panel. Its rule — stated in
// a comment at the top of the file — is that every figure that can be missing
// renders as an em dash, never as zero: "a rate of 0% and 'there were no samples'
// look identical in a table and mean opposite things about the service".
//
// The Go side already proves the data half (Measured, and ErrorRate being nil).
// This file proves the rendering half, which is a separate failure: correct data
// printed as 0.0% is the same lie as wrong data.

// summaryHtml is private, so the only way in is through the click handler that the
// binding installs. This builds the four nodes the binding reaches for, plus a
// window.__TAURI__ that answers get_gateway_observation with a chosen payload.
function mount(view) {
  const nodes = {};
  const makeNode = () => ({
    hidden: true,
    innerHTML: '',
    textContent: '',
    disabled: false,
    addEventListener: (_type, fn) => { nodes.handler = fn; },
  });
  const panel = {
    isConnected: true,
    querySelector: sel => {
      if (sel === '[data-gateway-observation]') return panel;
      if (sel === '[data-observation-run]') return nodes.run ??= makeNode();
      if (sel === '[data-observation-status]') return nodes.status ??= makeNode();
      if (sel === '[data-observation-body]') return nodes.body ??= makeNode();
      return null;
    },
    addEventListener: (_type, fn) => { nodes.handler = fn; },
  };
  globalThis.document = { querySelector: sel => (sel === '[data-gateway-observation]' ? panel : null) };
  globalThis.window = {
    __TAURI__: { core: { invoke: async () => {
      if (view instanceof Error) throw view;
      return view;
    } } },
  };
  bindGatewayObservation(panel);
  return { panel, nodes, click: () => nodes.handler({ target: { closest: () => nodes.run } }) };
}

// 1. Nothing measured: the rate must read as an em dash, not 0.0%, and the panel
//    must say why. This is the case the comment is about.
{
  const { nodes, click } = mount({
    configured: true,
    measured: false,
    requests: 3, ok: 3, failed: 0, interrupted: 0,
    percentiles: [],
    error_classes: [],
    windows: [],
  });
  await click();
  assert.ok(nodes.body.innerHTML.length > 0, 'the body is filled after a read');
  // The rate fields are absent here, so this assertion is about the measured:false
  // branch itself: no percentage at all may appear, not merely "not 0.0%". Written
  // as a single "not 0.0%" check it was shadowed by the non-finite case below —
  // whichever assertion runs first absorbs the mutation and the other never fires.
  assert.doesNotMatch(nodes.body.innerHTML, /[0-9.]+%/,
    'with no samples the panel must print no percentage whatsoever');
  assert.match(nodes.body.innerHTML, /尚无样本/,
    'the panel has to state that nothing was measured');
  assert.match(nodes.body.innerHTML, /不等于没有错误/,
    'the copy must separate "no samples" from "no errors"');
  assert.match(nodes.body.innerHTML, /分位未测量/, 'percentiles say they were not measured');
  assert.equal(nodes.status.textContent, '已读取账本，但尚无样本。',
    'the status line must not claim a plain success');
}

// 2. Measured and genuinely zero: this one DOES print 0.0%. Without this pair the
//    test above would pass if the panel simply never printed a percentage at all.
{
  const { nodes, click } = mount({
    configured: true, measured: true,
    requests: 2, ok: 2, failed: 0, interrupted: 0,
    error_rate: 0, completion_rate: 1,
    percentiles: [{ percentile: 50, value_ms: 12 }],
    error_classes: [],
    windows: [],
  });
  await click();
  assert.match(nodes.body.innerHTML, /错误率 0\.0%/, 'a measured zero is printed as 0.0%');
  assert.match(nodes.body.innerHTML, /完成率 100\.0%/);
  assert.match(nodes.body.innerHTML, /p50 12ms/, 'a percentile with a value is printed');
  assert.equal(nodes.status.textContent, '已读取账本。');
}

// 3. A malformed number is not a measurement either: non-finite rates go to the
//    em dash through the same rule, so a NaN can never appear in the table.
{
  const { nodes, click } = mount({
    configured: true, measured: true,
    requests: 1, ok: 1, failed: 0, interrupted: 0,
    error_rate: Number.NaN, completion_rate: 'not-a-number',
    percentiles: [], error_classes: [], windows: [],
  });
  await click();
  assert.doesNotMatch(nodes.body.innerHTML, /NaN/, 'NaN must never reach the panel');
  assert.match(nodes.body.innerHTML, /错误率 —/, 'a non-finite rate renders as an em dash');
}

// 4. Unconfigured is its own message, not an empty table: "not configured" and
//    "nothing happened yet" are different states.
{
  const { nodes, click } = mount({ configured: false });
  await click();
  assert.match(nodes.body.innerHTML, /未配置网关状态目录/);
}

// 5. A read failure is announced, not swallowed. The panel stays hidden rather
//    than showing an empty body that reads as "no data".
{
  const { nodes, click } = mount(new Error('ledger unreadable'));
  await click();
  assert.equal(nodes.body.hidden, true, 'a failed read leaves the body hidden');
  assert.match(nodes.status.textContent, /读取失败/);
  assert.match(nodes.status.textContent, /ledger unreadable/);
}

// 6. The section itself declares its scope: read-only, bucketed, never averaged
//    across windows. That sentence is the contract the numbers are read under.
{
  const html = gatewayObservationHtml();
  assert.match(html, /只读网关账本/);
  assert.match(html, /不跨窗口平均/);
  assert.match(html, /data-observation-body hidden/, 'the body starts hidden');
}

console.log('PASS: gateway observation renders missing figures as em dashes and measured zeros as numbers');

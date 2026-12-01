const esc = value => String(value ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const count = value => Number.isSafeInteger(value) && value >= 0;

// gatewayLedgerHtml renders the desktop's read-only view of a separately-run
// gateway journal.
//
// The three states the backend distinguishes stay distinct here, because
// folding them together is how a diagnostic lies:
//
//   - not configured: no gateway is connected. Nothing was measured.
//   - configured but unreadable: a gateway was connected, but its journal
//     could not be read. The reason travels verbatim.
//   - configured and readable: counts from the journal.
//
// A zero in the first two states would read as "no spend", which nobody
// measured. Only the third state may show numbers.
export function gatewayLedgerHtml(view) {
  const configured = view && view.configured === true;
  const heading = '<details class="usage-context" data-gateway-ledger><summary>网关账本<span>';
  if (!configured) {
    return heading + '未接入</span></summary>'
      + '<div class="usage-context-body"><p role="status">未配置网关状态目录，本机没有测量过网关花费。</p>'
      + '<p class="usage-context-limit">网关是独立进程，状态目录由使用者在 <code>gateway serve</code> 时指定；这里不猜路径。</p></div></details>';
  }
  // A readable view is one the backend could count AND left no reason behind.
  // Checking only the counts would accept a stale reason; checking only the
  // reason would accept a payload that never counted anything.
  const reason = String(view.reason ?? '').trim();
  const counted = count(view.entries) && count(view.requests) && count(view.attempts) && count(view.unlinked);
  const readable = counted && reason === '' && view.entries >= view.requests;
  if (!readable) {
    return heading + '待核对</span></summary>'
      + '<div class="usage-context-body"><p role="status">已配置状态目录，但未能读取账本。</p>'
      + (reason ? '<p class="usage-context-limit">' + esc(reason) + '</p>' : '')
      + '<p class="usage-context-limit">' + esc(view.dir) + '</p></div></details>';
  }
  const rows = [
    ['已记录请求', view.requests, '按 RequestID 去重'],
    ['上游尝试', view.attempts, '每次尝试一条记录'],
    ['无法归组的历史记录', view.unlinked, '早于 RequestID 的条目'],
    ['账本条目总数', view.entries, '含缓存命中'],
  ];
  const empty = view.entries === 0;
  return heading + (empty ? '已接入 · 暂无记录</span></summary>' : '已接入 · ' + esc(view.entries) + ' 条记录</span></summary>')
    + '<div class="usage-context-body">'
    + '<p>账本来自独立运行的网关进程，只读；写账本的不是本机采集。</p>'
    + (empty
      ? '<p role="status">网关已接入，账本里还没有任何记录。</p>'
      : '<div class="usage-context-scroll" tabindex="0" role="region" aria-label="网关账本计数"><table><thead><tr><th scope="col">计数</th><th scope="col">值</th><th scope="col">口径</th></tr></thead><tbody>'
        + rows.map(([label, value, basis]) => '<tr><td>' + esc(label) + '</td><td>' + esc(value) + '</td><td>' + esc(basis) + '</td></tr>').join('')
        + '</tbody></table></div>')
    + '<p class="usage-context-limit">' + esc(view.dir) + '</p></div></details>';
}

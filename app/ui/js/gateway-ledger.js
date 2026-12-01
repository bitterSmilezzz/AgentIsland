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

  const heading = '<details class="usage-context" data-gateway-ledger><summary>网关账本<span>';
  if (view?.configured === false) {
    return heading + '未接入</span></summary>'
      + '<div class="usage-context-body"><p role="status">在「设置 → 更多设置 → 网关账本」填写状态目录。</p>'
      + '</div></details>';
  }
  // A readable view is one the backend could count AND left no reason behind.
  // Checking only the counts would accept a stale reason; checking only the
  // reason would accept a payload that never counted anything.
  const reason = typeof view?.reason === 'string' ? view.reason.trim() : '';
  const readable = view?.configured === true && !reason
    && [view.entries, view.requests, view.attempts, view.unlinked].every(count)
    && Math.max(view.requests, view.attempts) <= view.entries - view.unlinked;
  if (!readable) {
    return heading + '待核对</span></summary>'
      + '<div class="usage-context-body"><p role="status">未能读取网关账本。</p>'
      + (reason ? '<p class="usage-context-limit">' + esc(reason) + '</p>' : '')
      + (view?.dir ? '<p class="usage-context-limit">' + esc(view.dir) + '</p>' : '')
      + '</div></details>';
  }
  const accounts = Array.isArray(view?.accounts) ? view.accounts.filter(r => r && typeof r.name === 'string' && count(r.intents)) : [];
  const rows = [
    ['已记录请求', view.requests, '按 RequestID 去重'],
    ['上游尝试', view.attempts, '每次尝试一条记录'],
    ['无法归组的历史记录', view.unlinked, '早于 RequestID 的条目'],
    ['账本条目总数', view.entries, '含缓存命中'],
  ];
  const empty = view.entries === 0;
  return heading + (empty ? '已接入 · 暂无记录</span></summary>' : '已接入 · ' + esc(view.entries) + ' 条记录</span></summary>')
    + '<div class="usage-context-body">'
    + '<p>下表统计网关账本中保留的记录。</p>'
    + (empty
      ? '<p role="status">网关已接入，账本里还没有任何记录。</p>'
      : '<div class="usage-context-scroll" tabindex="0" role="region" aria-label="网关账本计数"><table><thead><tr><th scope="col">计数</th><th scope="col">值</th><th scope="col">口径</th></tr></thead><tbody>'
        + rows.map(([label, value, basis]) => '<tr><td>' + esc(label) + '</td><td>' + esc(value) + '</td><td>' + esc(basis) + '</td></tr>').join('')
        + (accounts.length
          ? '</tbody></table></div><div class="usage-context-scroll" tabindex="0" role="region" aria-label="账号分组"><table><thead><tr><th scope="col">账号</th><th scope="col">记录条数</th><th scope="col">口径</th></tr></thead><tbody>'
            + accounts.map(r => '<tr><td>' + esc(r.name) + '</td><td>' + esc(r.intents) + '</td><td>冻结进账本的 account 字段</td></tr>').join('')
            + '</tbody></table></div>'
          : '</tbody></table></div>'))
    + '<p class="usage-context-limit">' + esc(view.dir) + '</p></div></details>';
}

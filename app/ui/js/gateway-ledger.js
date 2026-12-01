const esc = value => String(value ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const count = value => Number.isSafeInteger(value) && value >= 0;

function validBreakdown(arr) {
  if (arr == null) return true;
  return Array.isArray(arr) && arr.every(r => r && typeof r.name === 'string' && count(r.records));
}

function breakdownTable(aria, headers, rows, basis) {
  if (!rows.length) return '';
  return '<div class="usage-context-scroll" tabindex="0" role="region" aria-label="' + esc(aria) + '"><table><thead><tr>'
    + headers.map(h => '<th scope="col">' + esc(h) + '</th>').join('')
    + '</tr></thead><tbody>'
    + rows.map(r => '<tr><td>' + esc(r.name) + '</td><td>' + esc(r.records) + '</td><td>' + esc(basis) + '</td></tr>').join('')
    + '</tbody></table></div>';
}

// gatewayLedgerHtml renders the desktop's read-only view of a separately-run
// gateway journal.
function billSection(view) {
  if (view?.billing_configured !== true) {
    return '<p class="usage-context-limit" role="status">未配置网关配置文件：不显示金额，因为没人测量过花费。</p>';
  }
  const reason = typeof view?.billing_reason === 'string' ? view.billing_reason.trim() : '';
  if (reason || !view?.bill) {
    return '<p class="usage-context-limit" role="status">无法计价：' + esc(reason || '账本或价目表不可用') + '</p>';
  }
  const bill = view.bill;
  const rows = (bill.tokens || []).filter(t => t && typeof t.token === 'string' && count(t.micro));
  const head = '<p>计价单位：' + esc(bill.micro_unit || '') + '；完整：' + (bill.complete ? '是' : '否')
    + '；未计价 ' + esc(bill.unpriced) + ' 条；中断 ' + esc(bill.interrupted) + ' 条。</p>';
  const groups = (list) => (Array.isArray(list) ? list : [])
    .filter(r => r && typeof r.name === 'string' && count(r.micro) && count(r.requests) && count(r.unpriced))
    .map(r => '<tr><td>' + esc(r.name) + '</td><td>' + esc(r.requests) + '</td><td>' + esc(r.micro) + '</td></tr>')
    .join('');
  const groupTable = (aria, label, list, basis) => {
    const body = groups(list);
    if (!body) return '';
    return '<div class="usage-context-scroll" tabindex="0" role="region" aria-label="' + esc(aria) + '"><table><thead><tr><th scope="col">' + esc(label) + '</th><th scope="col">请求</th><th scope="col">微单位</th></tr></thead><tbody>'
      + body + '</tbody></table><p class="usage-context-limit">' + esc(basis) + '</p></div>';
  };
  const extra = groupTable('按账号计费', '账号', bill.accounts, '按请求时冻结进账本的 account 分组')
    + groupTable('按项目计费', '项目', bill.projects, '按请求时冻结进账本的 project 分组')
    + groupTable('按模型计费', '模型', bill.models, '按请求时冻结进账本的 route model 分组（价目表按它定价）');
  if (!rows.length && !extra) return head + '<p role="status">没有可计价的记录。</p>';
  return head + (rows.length
    ? '<div class="usage-context-scroll" tabindex="0" role="region" aria-label="费用分组"><table><thead><tr><th scope="col">令牌</th><th scope="col">请求</th><th scope="col">微单位</th></tr></thead><tbody>'
      + rows.map(t => '<tr><td>' + esc(t.token) + '</td><td>' + esc(t.requests) + '</td><td>' + esc(t.micro) + '</td></tr>').join('')
      + '</tbody></table></div>'
    : '')
    + extra;
}

const quotaScopes = { token: '令牌', group: '令牌组', route: '路由' };

// quotaSection renders the declared allowances with their recorded usage.
//
// It is separate from the bill on purpose: an allowance is compared against
// tokens when a request is admitted, so it holds even when no price table can
// be used. A row is only rendered when it is a complete, sane row — a partially
// written one would read as a limit nobody declared.
function quotaSection(list) {
  const rows = (Array.isArray(list) ? list : [])
    .filter(r => r && quotaScopes[r.scope] && typeof r.name === 'string' && r.name !== ''
      && count(r.limit) && r.limit > 0 && count(r.used))
    .map(r => '<tr><td>' + esc(quotaScopes[r.scope]) + '</td><td>' + esc(r.name) + '</td><td>' + esc(r.used) + '</td><td>' + esc(r.limit) + '</td></tr>');
  if (!rows.length) return '';
  return '<div class="usage-context-scroll" tabindex="0" role="region" aria-label="额度"><table><thead><tr><th scope="col">范围</th><th scope="col">名称</th><th scope="col">已用 token</th><th scope="col">上限 token</th></tr></thead><tbody>'
    + rows.join('') + '</tbody></table>'
    + '<p class="usage-context-limit">以 token 计量，与金额无关：网关准入时比较的就是它。未声明额度的项不在此列，那表示不限量，不是上限为零。已用取账本的 input+output，缓存命中不计。</p></div>';
}

export function gatewayLedgerHtml(view) {

  const heading = '<details class="usage-context" data-gateway-ledger><summary>网关账本<span>';
  if (view?.configured === false) {
    return heading + '未接入</span></summary>'
      + '<div class="usage-context-body"><p role="status">在「设置 → 更多设置 → 网关账本」填写状态目录。</p>'
      + '</div></details>';
  }
  const reason = typeof view?.reason === 'string' ? view.reason.trim() : '';
  const countsOk = view && [view.entries, view.requests, view.attempts, view.unlinked].every(count)
    && Math.max(view.requests, view.attempts) <= view.entries - view.unlinked;
  const breakdownsOk = validBreakdown(view?.accounts) && validBreakdown(view?.models);
  const readable = view?.configured === true && !reason && countsOk && breakdownsOk;
  if (!readable) {
    return heading + '待核对</span></summary>'
      + '<div class="usage-context-body"><p role="status">未能读取网关账本。</p>'
      + (reason ? '<p class="usage-context-limit">' + esc(reason) + '</p>' : '')
      + (view?.dir ? '<p class="usage-context-limit">' + esc(view.dir) + '</p>' : '')
      + '</div></details>';
  }
  const accounts = (view.accounts || []).filter(r => count(r.records));
  const models = (view.models || []).filter(r => count(r.records));
  const rows = [
    ['已记录请求', view.requests, '按 RequestID 去重'],
    ['上游尝试', view.attempts, '每次尝试一条记录'],
    ['无法归组的历史记录', view.unlinked, '早于 RequestID 的条目'],
    ['账本条目总数', view.entries, '含缓存命中'],
  ];
  const empty = view.entries === 0;
  const mainTable = empty
    ? '<p role="status">网关已接入，账本里还没有任何记录。</p>'
    : '<div class="usage-context-scroll" tabindex="0" role="region" aria-label="网关账本计数"><table><thead><tr><th scope="col">计数</th><th scope="col">值</th><th scope="col">口径</th></tr></thead><tbody>'
      + rows.map(([label, value, basis]) => '<tr><td>' + esc(label) + '</td><td>' + esc(value) + '</td><td>' + esc(basis) + '</td></tr>').join('')
      + '</tbody></table></div>';
  const extra = breakdownTable('账号分组', ['账号', '记录条数', '口径'], accounts, '冻结进账本的 account 字段')
    + breakdownTable('模型分组', ['模型', '记录条数', '口径'], models, '冻结进账本的 route model 字段')
    + quotaSection(view.quotas)
    + billSection(view);
  return heading + (empty ? '已接入 · 暂无记录</span></summary>' : '已接入 · ' + esc(view.entries) + ' 条记录</span></summary>')
    + '<div class="usage-context-body"><p>下表统计网关账本中保留的记录。</p>' + mainTable + extra
    + '<p class="usage-context-limit">' + esc(view.dir) + '</p></div></details>';
}

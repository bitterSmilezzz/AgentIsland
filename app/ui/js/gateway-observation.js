import { pageRequest } from './page-host.js';
import { invoke } from './tauri.js';

const esc = value => String(value ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const pct = value => (typeof value === 'number' && Number.isFinite(value))
  ? (value * 100).toFixed(1) + '%'
  : '—';

// Every figure that can be missing renders as an em dash, never as zero. A rate
// of 0% and "there were no samples" look identical in a table and mean opposite
// things about the service.
export function gatewayObservationHtml() {
  return `<section class="settings-section gateway-observation" data-gateway-observation>
    <h2>网关观测</h2>
    <p class="sb-hint">只读网关账本：请求数、错误率、延迟分位与错误分类。窗口按请求时间分桶，不跨窗口平均。</p>
    <button type="button" class="mini-btn" data-observation-run>读取当前账本</button>
    <p class="sb-note" role="status" data-observation-status hidden></p>
    <div data-observation-body hidden></div>
  </section>`;
}

function summaryHtml(view) {
  if (!view.configured) return '<p role="status">未配置网关状态目录：没有可读取的账本。</p>';
  if (view.reason) return '<p role="status">' + esc(view.reason) + '</p>';
  const rows = [
    ['已服务请求', esc(view.requests)],
    ['成功', esc(view.ok)],
    ['失败', esc(view.failed)],
    ['中断', esc(view.interrupted)],
  ];
  const table = '<table><thead><tr><th scope="col">项</th><th scope="col">值</th></tr></thead><tbody>'
    + rows.map(([k, v]) => '<tr><td>' + k + '</td><td>' + v + '</td></tr>').join('') + '</tbody></table>';
  const rates = view.measured
    ? '<p>错误率 ' + pct(view.error_rate) + '；完成率 ' + pct(view.completion_rate) + '。</p>'
    : '<p role="status">尚无样本：错误率与完成率未测量，不等于没有错误。</p>';
  const percentiles = (Array.isArray(view.percentiles) ? view.percentiles : []).length
    ? '<p>分位：' + view.percentiles.map(q => 'p' + esc(q.percentile) + ' ' + esc(q.value_ms) + 'ms').join(' · ') + '</p>'
    : '<p role="status">分位未测量（没有带延迟的样本；缓存命中不计入）。</p>';
  const classes = (Array.isArray(view.error_classes) ? view.error_classes : []).length
    ? '<p>错误分类：' + view.error_classes.map(c => esc(c.class) + ' ×' + esc(c.count)).join(' · ') + '</p>'
    : '';
  const windows = (Array.isArray(view.windows) ? view.windows : []).length
    ? '<h3>窗口</h3><table><thead><tr><th scope="col">起点</th><th scope="col">请求</th><th scope="col">失败</th><th scope="col">中断</th><th scope="col">分位</th></tr></thead><tbody>'
      + view.windows.map(w => '<tr><td>' + esc(w.start_ms) + '</td><td>' + esc(w.requests) + '</td><td>' + esc(w.failed)
        + '</td><td>' + esc(w.interrupted) + '</td><td>'
        + (Array.isArray(w.percentiles) ? w.percentiles.map(q => 'p' + esc(q.percentile) + ' ' + esc(q.value_ms) + 'ms').join(' · ') : '—')
        + '</td></tr>').join('') + '</tbody></table>'
    : '';
  return table + rates + percentiles + classes + windows;
}

export function bindGatewayObservation(root = document) {
  const scope = typeof root?.querySelector === 'function' ? root : root?.ownerDocument ?? root;
  const panel = scope?.querySelector?.('[data-gateway-observation]') ?? null;
  if (!panel?.querySelector || !panel.addEventListener) return;
  const run = panel.querySelector('[data-observation-run]');
  const status = panel.querySelector('[data-observation-status]');
  const body = panel.querySelector('[data-observation-body]');
  if (!run || !status || !body) return;
  const announce = message => { status.textContent = message; status.hidden = !message; };
  const clear = () => { body.innerHTML = ''; body.hidden = true; announce(''); };
  panel.clearGatewayObservation = clear;
  panel.addEventListener('click', async event => {
    const button = event.target.closest?.('[data-observation-run]');
    if (!button) return;
    const current = pageRequest(panel);
    run.disabled = true;
    clear();
    announce('正在读取…');
    try {
      const view = await invoke('get_gateway_observation', { windowMs: 0 });
      if (!current()) return;
      body.innerHTML = summaryHtml(view);
      body.hidden = false;
      announce(view.measured ? '已读取账本。' : '已读取账本，但尚无样本。');
    } catch (error) {
      if (current()) announce('读取失败：' + (error?.message ?? error));
    } finally {
      if (current()) run.disabled = false;
    }
  });
}

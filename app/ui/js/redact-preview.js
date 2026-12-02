import { pageRequest } from './page-host.js';
import { invoke } from './tauri.js';

const kindLabels = new Map([
  ['secret', '密钥'], ['id_card', '身份证号'], ['bank_card', '银行卡号'], ['uscc', '统一社会信用代码'],
  ['phone', '手机号'], ['email', '邮箱'], ['ipv4', 'IPv4 地址'], ['person_name', '姓名'],
]);

const escHtml = value => String(value ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));

// highlightHtml renders the previewed text with every rewritten span marked.
//
// It slices preview.text — the same string that is shown and the same text that
// would go out — so a mark cannot point at anything the gateway would not send;
// there is no second copy of the text to drift. Offsets are counted in code
// points, matching the engine's runes and what [...text] yields: a byte offset
// would cut a Chinese character or an emoji in half and mark the wrong span.
// Every piece is escaped on its own, so a sample that contains markup stays
// text instead of becoming structure.
function highlightHtml(preview) {
  const text = String(preview?.text ?? '');
  const points = [...text];
  const hits = (Array.isArray(preview?.lines) ? preview.lines : [])
    .filter(line => line && Number.isSafeInteger(line.start) && Number.isSafeInteger(line.end)
      && line.start >= 0 && line.end > line.start && line.end <= points.length)
    .sort((left, right) => left.start - right.start);
  if (!hits.length) return escHtml(text);
  let html = '';
  let cursor = 0;
  for (const hit of hits) {
    // A span that starts before the previous one ended is not renderable as
    // nested marks; skip it rather than reordering the text under the reader.
    if (hit.start < cursor) continue;
    const label = kindLabels.get(hit.kind) ?? hit.kind;
    html += escHtml(points.slice(cursor, hit.start).join(''))
      + '<mark class="redact-hit" data-redact-hit="' + escHtml(hit.kind) + '" title="'
      + escHtml(label + ' → ' + String(hit.replacement ?? '')) + '">'
      + escHtml(points.slice(hit.start, hit.end).join('')) + '</mark>';
    cursor = hit.end;
  }
  return html + escHtml(points.slice(cursor).join(''));
}

export function redactPreviewHtml() {
  return `<section class="settings-section redact-preview" data-redact-preview>
    <h2>出站脱敏预览</h2>
    <p class="sb-hint">使用已保存的网关配置，在本机处理样例文本。占位符编号仅供预览。</p>
    <label class="redact-preview-field">
      <span>样例文本</span>
      <textarea data-redact-sample rows="4" maxlength="8192" autocomplete="off" spellcheck="false"></textarea>
    </label>
    <button type="button" class="mini-btn" data-redact-run disabled>预览脱敏</button>
    <p class="sb-note" role="status" data-redact-status hidden></p>
    <pre data-redact-result aria-label="预览文本" tabindex="0" hidden></pre>
  </section>`;
}

export function bindRedactPreview(root = document) {
  // 调用方可能传 document（默认值）、设置页根元素，或回归测试里的轻量桩。
  // 三者都没有保证有 querySelector：元素本身就没有，直接调用会在挂载时抛错，
  // 把整个设置页打不开——update-panel.js 的注释记着同一个坑，本轮又踩了一次。
  const scope = typeof root?.querySelector === 'function' ? root : root?.ownerDocument ?? root;
  const panel = scope?.querySelector?.('[data-redact-preview]') ?? null;
  if (!panel?.querySelector || !panel.addEventListener) return;
  const input = panel.querySelector('[data-redact-sample]');
  const run = panel.querySelector('[data-redact-run]');
  const status = panel.querySelector('[data-redact-status]');
  const result = panel.querySelector('[data-redact-result]');
  // 面板不在「更多设置」里（或桩里没有 closest）时不要抛：绑定失败不该毁掉整页。
  const more = panel.closest?.('[data-settings-more]') ?? null;
  if (!input || !run || !status || !result) return;
  const announce = (message) => {
    status.textContent = message;
    status.hidden = !message;
  };
  const invalidate = () => {
    pageRequest(panel);
    result.textContent = '';
    result.hidden = true;
    announce('');
    run.disabled = !input.value.trim();
  };
  panel.clearRedactPreview = () => { input.value = ''; invalidate(); };
  input.addEventListener('input', invalidate);
  (typeof scope?.querySelector === 'function' ? scope : null)?.querySelector('[data-set="gateway_config_path"]')?.addEventListener('input', invalidate);
  more?.addEventListener?.('toggle', () => { if (!more.open) panel.clearRedactPreview(); });

  run.addEventListener('click', async () => {
    const text = input.value;
    if (!text.trim()) return;
    const current = pageRequest(panel);
    run.disabled = true;
    result.hidden = true;
    result.textContent = '';
    announce('正在预览…');
    try {
      const { enabled, preview } = await invoke('redact_preview', { text });
      if (!current() || (more && !more.open)) return;
      if (!enabled) {
        announce('脱敏已停用，样例原文保持不变。');
      } else {
        const clear = (preview.in_clear ?? []).map(kind => kindLabels.get(kind) ?? kind);
        const count = `改写 ${preview.total} 处。`;
        announce(clear.length ? `${count}未启用保护的类别：${clear.join('、')}。` : count);
      }
      result.innerHTML = highlightHtml(preview);
      result.hidden = false;
    } catch (error) {
      if (current() && (more === null || more.open)) announce(`预览失败：${error.message ?? error}`);
    } finally {
      if (current()) run.disabled = !input.value.trim();
    }
  });
}

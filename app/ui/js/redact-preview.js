import { pageRequest } from './page-host.js';
import { invoke } from './tauri.js';

const kindLabels = new Map([
  ['secret', '密钥'], ['id_card', '身份证号'], ['bank_card', '银行卡号'], ['uscc', '统一社会信用代码'],
  ['phone', '手机号'], ['email', '邮箱'], ['ipv4', 'IPv4 地址'], ['person_name', '姓名'],
]);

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

export function bindRedactPreview(root) {
  const panel = root.querySelector('[data-redact-preview]');
  if (!panel) return;
  const input = panel.querySelector('[data-redact-sample]');
  const run = panel.querySelector('[data-redact-run]');
  const status = panel.querySelector('[data-redact-status]');
  const result = panel.querySelector('[data-redact-result]');
  const more = panel.closest('[data-settings-more]');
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
  root.querySelector('[data-set="gateway_config_path"]')?.addEventListener('input', invalidate);
  more.addEventListener('toggle', () => { if (!more.open) panel.clearRedactPreview(); });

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
      if (!current() || !more.open) return;
      if (!enabled) {
        announce('脱敏已停用，样例原文保持不变。');
      } else {
        const clear = (preview.in_clear ?? []).map(kind => kindLabels.get(kind) ?? kind);
        const count = `改写 ${preview.total} 处。`;
        announce(clear.length ? `${count}未启用保护的类别：${clear.join('、')}。` : count);
      }
      result.textContent = preview.text;
      result.hidden = false;
    } catch (error) {
      if (current() && more.open) announce(`预览失败：${error.message ?? error}`);
    } finally {
      if (current()) run.disabled = !input.value.trim();
    }
  });
}

import assert from 'node:assert/strict';
import { readFile, writeFile } from 'node:fs/promises';

const { chromium } = await import(process.env.TEST_BROWSER_MODULE);
const url = new URL(process.env.AGENTISLAND_GO_DESKTOP_URL);
assert.equal(url.hostname, '127.0.0.1');
const browser = await chromium.launch({ executablePath: process.env.TEST_CHROMIUM_PATH });
try {
  const page = await browser.newPage({ viewport: { width: 1100, height: 780 } });
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.goto(new URL('/?shell=workbench', url).href);
  const root = page.locator('[data-settings-root]');
  await root.locator('[data-set="appearance"]').waitFor();
  const file = process.env.AGENTISLAND_GO_DESKTOP_SETTINGS;
  const load = async () => JSON.parse(await readFile(file, 'utf8'));
  const read = async () => page.evaluate(async () => {
    const response = await fetch('/api/invoke', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ cmd: 'get_settings', args: {} }),
    });
    return response.json();
  });

  await root.locator('[data-set="appearance"]').selectOption('dark');
  await page.waitForFunction(async () => {
    const response = await fetch('/api/invoke', {
      method: 'POST', headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ cmd: 'get_settings', args: {} }),
    });
    return (await response.json()).appearance === 'dark';
  });
  assert.equal((await load()).appearance, 'dark');

  await root.locator('[data-set="play_completion_sound"]').uncheck();
  await page.waitForFunction(async () => {
    const response = await fetch('/api/invoke', {
      method: 'POST', headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ cmd: 'get_settings', args: {} }),
    });
    return (await response.json()).play_completion_sound === false;
  });
  const saved = await load();
  assert.equal(saved.play_completion_sound, false);
  assert.equal(saved.sidebar_width, 420);
  assert.deepEqual(saved.disabled_agents, ['continue']);
  const live = await read();
  assert.equal(live.appearance, 'dark');
  await root.locator('[data-settings-more] > summary').click();
  const panel = root.locator('[data-redact-preview]');
  const input = panel.getByRole('textbox', { name: '样例文本' });
  const run = panel.getByRole('button', { name: '预览脱敏' });
  const output = panel.locator('[data-redact-result]');
  assert.equal(await run.isDisabled(), true);
  const address = ['fixture', 'example.test'].join('@');
  const sample = '<b>' + address + '</b>';
  await input.fill(sample);
  await run.click();
  await panel.getByRole('status').filter({ hasText: '请先保存网关配置文件路径' }).waitFor();
  assert.equal(await output.isHidden(), true);

  const config = process.env.AGENTISLAND_REDACT_PREVIEW_CONFIG;
  const pathField = root.locator('[data-set="gateway_config_path"]');
  await pathField.fill(config);
  await pathField.blur();
  await page.waitForFunction(async path => {
    const settings = await window.__TAURI__.core.invoke('get_settings');
    return settings.gateway_config_path === path;
  }, config);
  await run.click();
  await output.waitFor();
  assert.equal(await output.textContent(), '<b>[[EMAIL_1]]</b>');
  assert.equal(await output.locator('b').count(), 0);
  // The rewritten span is marked in place, so the operator sees which occurrence
  // changed instead of hunting through the sample.
  const marks = output.locator('mark.redact-hit');
  assert.equal(await marks.count(), 1);
  assert.equal(await marks.textContent(), '[[EMAIL_1]]');
  assert.equal(await marks.getAttribute('data-redact-hit'), 'email');
  // The mark sits exactly where the placeholder sits: everything before it is
  // the escaped prefix, so the sample's markup never became structure.
  assert.match(await output.innerHTML(), /^&lt;b&gt;<mark /);
  const previewStatus = await panel.getByRole('status').textContent();
  assert.match(previewStatus, /改写 1 处/);
  assert.match(previewStatus, /手机号/);
  assert.match(previewStatus, /姓名/);

  const configured = await readFile(config, 'utf8');
  await writeFile(config, configured.replace('enabled: true', 'enabled: false'));
  await run.click();
  await panel.getByRole('status').filter({ hasText: '脱敏已停用' }).waitFor();
  assert.equal(await output.textContent(), sample);
  // Nothing was rewritten, so nothing may be marked: a mark here would claim a
  // rewrite that did not happen.
  assert.equal(await output.locator('mark.redact-hit').count(), 0);
  const rawSettings = await readFile(file, 'utf8');
  assert.equal(rawSettings.includes(address), false);

  await page.locator('.wb-nav-item[data-wb-nav="remote"]').click();
  await page.locator('.wb-nav-item[data-wb-nav="settings"]').click();
  assert.equal(await input.inputValue(), '');
  assert.equal(await output.textContent(), '');
  assert.equal(await output.isHidden(), true);
  assert.equal(await run.isDisabled(), true);

  assert.deepEqual(errors, []);
  console.log('Go desktop settings persisted controls and previewed redaction through the Go bridge');
} finally {
  await browser.close();
}

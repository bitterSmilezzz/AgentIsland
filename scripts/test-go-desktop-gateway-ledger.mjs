import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';

const { chromium } = await import(process.env.TEST_BROWSER_MODULE);
const url = new URL('/?shell=workbench', process.env.AGENTISLAND_GO_DESKTOP_URL);
assert.equal(url.hostname, '127.0.0.1');
const browser = await chromium.launch({ executablePath: process.env.TEST_CHROMIUM_PATH });
try {
  const page = await browser.newPage({ viewport: { width: 1100, height: 780 } });
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const nav = name => page.locator('.wb-nav-item[data-wb-nav="' + name + '"]');
  const host = page.locator('.wb-content [data-gateway-ledger-root]');
  const panel = host.locator('[data-gateway-ledger]');
  const loadPanel = async () => {
    if (await nav('tokenAnalytics').getAttribute('aria-current') !== 'page') await nav('tokenAnalytics').click();
    await host.locator('xpath=self::*[@aria-busy="false"]').waitFor({ timeout: 5000 });
  };
  const settingsFile = process.env.AGENTISLAND_GO_DESKTOP_SETTINGS;
  const saveDirectory = async directory => {
    await nav('settings').click();
    const advanced = page.locator('.wb-content [data-settings-more]');
    if (await advanced.getAttribute('open') === null) {
      await advanced.locator('summary').click();
    }
    const input = advanced.getByRole('textbox', { name: /网关状态目录/ });
    await input.fill(directory);
    const saved = page.waitForResponse(response => response.request().method() === 'POST'
      && response.url().endsWith('/api/invoke') && response.request().postDataJSON().cmd === 'patch_settings',
      { timeout: 5000 });
    await input.press('Tab');
    assert.equal((await saved).status(), 200);
    assert.equal(JSON.parse(await readFile(settingsFile, 'utf8')).gateway_state_dir ?? '', directory);
  };
  const summary = () => panel.locator('summary').innerText();
  const root = process.env.AGENTISLAND_GATEWAY_FIXTURE;

  await page.goto(url.href);
  await loadPanel();
  assert.match(await summary(), /未接入/);
  assert.equal(await panel.locator('table').count(), 0);

  const usageHost = page.locator('.wb-content [data-report-root]');
  const usageTotals = usageHost.locator('.usage-totals');
  const reportResponse = { usage: null, unaccounted: 2, hourly30d: [], models24h: [] };
  const renderLocalUsage = async () => {
    await nav('settings').click();
    await loadPanel();
    await usageHost.locator('xpath=self::*[@aria-busy="false"]').waitFor({ timeout: 5000 });
  };
  const sendLocalUsage = async route => {
    if (route.request().postDataJSON()?.cmd === 'get_report') {
      await route.fulfill({ json: reportResponse });
    } else await route.continue();
  };
  await page.route('**/api/invoke', sendLocalUsage);
  await renderLocalUsage();
  assert.match(await usageHost.innerText(), /暂无用量明细 · 2 个源没计入/);
  assert.equal(await usageTotals.count(), 0);

  reportResponse.usage = { tokens24h: 0, tokens_total: 0, cost24h: 0 };
  delete reportResponse.unaccounted;
  await renderLocalUsage();
  assert.equal(await usageTotals.locator('.big-num').first().innerText(), '0');
  assert.equal(await usageTotals.locator('[data-usage-coverage]').count(), 0);
  const forecast = usageHost.locator('.usage-forecast');
  assert.equal(await forecast.locator('.big-num').first().innerText(), '0');

  reportResponse.usage = { tokens24h: 45, tokens_total: 45, cost24h: 0.5 };
  await renderLocalUsage();
  assert.ok(Number(await forecast.locator('.big-num').first().innerText()) > 0);
  assert.match(await forecast.locator('.big-num').nth(1).innerText(), /^~\$/);

  reportResponse.unaccounted = 1;
  await renderLocalUsage();
  assert.equal(await usageTotals.locator('.big-num').first().innerText(), '45');
  assert.equal(await usageTotals.locator('[data-usage-coverage]').innerText(), '1 个源没计入');
  assert.equal(await forecast.locator('.big-num').count(), 0);
  assert.match(await forecast.innerText(), /用量来源不完整.*暂无法预估/);
  await page.unroute('**/api/invoke', sendLocalUsage);

  await saveDirectory(join(root, 'missing'));
  await loadPanel();
  assert.match(await summary(), /待核对/);
  assert.equal(await panel.locator('table').count(), 0);

  await saveDirectory(join(root, 'empty'));
  await loadPanel();
  assert.match(await summary(), /已接入 · 暂无记录/);
  assert.equal(await panel.locator('table').count(), 0);

  await saveDirectory(join(root, 'used'));
  await page.route('**/api/invoke', async route => {
    const command = route.request().postDataJSON()?.cmd;
    if (command === 'get_report') await route.fulfill({ status: 503 });
    else await route.continue();
  });
  await loadPanel();
  await page.locator('.wb-content [data-usage-read-error]').waitFor();
  assert.match(await summary(), /已接入 · 3 条记录/);
  await panel.locator('summary').click();
  const count = label => panel.getByRole('row').filter({ has: page.getByText(label, { exact: true }) }).getByRole('cell').nth(1).innerText();
  assert.equal(await count('已记录请求'), '1');
  assert.equal(await count('上游尝试'), '2');
  assert.equal(await count('无法归组的历史记录'), '1');
  assert.equal(await count('账本条目总数'), '3');
  await page.unroute('**/api/invoke');
  await saveDirectory('');
  await loadPanel();
  assert.match(await summary(), /未接入/);
  assert.deepEqual(errors, []);
  console.log('Chromium verified gateway ledger states through the real Go bridge');
} finally {
  await browser.close();
}

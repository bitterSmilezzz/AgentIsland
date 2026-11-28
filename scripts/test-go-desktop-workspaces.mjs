import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const { chromium } = await import(process.env.TEST_BROWSER_MODULE);
const url = new URL(process.env.AGENTISLAND_GO_DESKTOP_URL);
assert.equal(url.hostname, '127.0.0.1');
const browser = await chromium.launch({ executablePath: process.env.TEST_CHROMIUM_PATH });
try {
  const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.goto(new URL('/?shell=workbench', url).href);
  const root = page.locator('[data-workspaces-root]');
  await root.locator('[data-workspace-list]').waitFor();
  const file = process.env.AGENTISLAND_GO_DESKTOP_WORKSPACES;
  const load = async () => JSON.parse(await readFile(file, 'utf8'));

  // The editor starts collapsed; open it before touching its fields.
  await root.locator('[data-workspace-editor] > summary').click();
  await root.locator('[data-workspace-form] input[name="name"]').fill('浏览器组合');
  // The tool picker starts collapsed too.
  await root.locator('.workspace-tool-picker > summary').click();
  await root.locator('[data-workspace-tool][value="dim"]').check();
  await root.locator('[data-workspace-form] button[type="submit"]').click();
  await root.getByText('已保存到本机。').waitFor();
  const saved = await load();
  assert.equal(saved.revision, 1);
  assert.equal(saved.items.length, 1);
  assert.equal(saved.items[0].draft.name, '浏览器组合');
  assert.deepEqual(saved.items[0].draft.tools, ['dim']);

  const id = saved.items[0].id;
  await root.locator('[data-workspace-open="' + id + '"]').click();
  await root.locator('[data-workspace-title]').waitFor();
  assert.equal(await root.locator('[data-workspace-title]').textContent(), '浏览器组合');
  const steps = await root.locator('[data-workspace-steps] li').allTextContents();
  assert.equal(steps.length, 1, 'one tool step: ' + JSON.stringify(steps));
  assert.ok(steps[0].includes('智能体'), steps[0]);

  await root.locator('[data-workspace-close]').click();
  await root.locator('[data-workspace-remove="' + id + '"]').click();
  await root.getByText('已移除组合；项目、档位和布局保留。').waitFor();
  const afterRemove = await load();
  assert.equal(afterRemove.revision, 2);
  assert.equal(afterRemove.items.length, 0);
  assert.deepEqual(errors, []);
  console.log('Go desktop workspaces rendered, saved, previewed and removed in Chromium');
} finally {
  await browser.close();
}

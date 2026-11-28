import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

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
  assert.deepEqual(errors, []);
  console.log('Go desktop settings rendered and saved select and boolean changes');
} finally {
  await browser.close();
}

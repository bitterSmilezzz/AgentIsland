import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const { chromium } = await import(process.env.TEST_BROWSER_MODULE);
const url = new URL(process.env.AGENTISLAND_GO_DESKTOP_URL);
assert.equal(url.hostname, '127.0.0.1');
const browser = await chromium.launch({ executablePath: process.env.TEST_CHROMIUM_PATH });
try {
  const page = await browser.newPage({ viewport: { width: 1100, height: 750 } });
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.goto(new URL('/?shell=workbench', url).href);
  const root = page.locator('[data-schedules-root]');
  await root.getByText(/job-0/).waitFor();
  const form = page.locator('[data-schedule-form]');
  await form.locator('[name=id]').fill('wails-job');
  await form.locator('[name=hour]').fill('11');
  await form.getByRole('button', { name: '新建任务' }).click();
  await root.getByText(/wails-job/).waitFor();
  await root.locator('[data-schedule-pause="wails-job"]').click();
  await root.getByText(/wails-job.*暂停/).waitFor();
  const storePath = process.env.AGENTISLAND_GO_DESKTOP_STORE;
  const load = async () => JSON.parse(await readFile(storePath, 'utf8'));
  assert.deepEqual((await load()).tasks.find(task => task.id === 'wails-job').spec,
    { hour: 11, kind: 'daily', minute: 0 });
  assert.equal((await load()).tasks.find(task => task.id === 'wails-job').state, 'paused');
  await root.locator('[data-schedule-remove="wails-job"]').click();
  await root.getByText(/wails-job/).waitFor({ state: 'detached' });
  assert.deepEqual((await load()).tasks.map(task => task.id), ['job-0']);
  assert.deepEqual(errors, []);
  console.log('Go desktop schedules rendered and saved add, pause, and remove in Chromium');
} finally {
  await browser.close();
}

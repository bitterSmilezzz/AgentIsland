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
  const root = page.locator('[data-todo-root]');
  try {
    await root.locator('[data-todo-input]').waitFor({ timeout: 6000 });
  } catch (error) {
        throw error;
  }

  const add = async text => {
    const input = root.locator('[data-todo-input]');
    await input.fill(text);
    await input.press('Enter');
  };
  const load = async () => JSON.parse(await readFile(process.env.AGENTISLAND_GO_DESKTOP_TODOS, 'utf8'));

  await add('第一条');
  await root.locator('[data-todo-row="1"]').waitFor();
  assert.equal((await load())[0].text, '第一条');

  await root.locator('[data-toggle="1"]').click();
  await root.locator('[data-toggle="1"][aria-checked="true"]').waitFor();
  assert.equal((await load())[0].done, true);
  await root.locator('[data-toggle="1"]').click();
  await root.locator('[data-toggle="1"][aria-checked="false"]').waitFor();

  await root.locator('[data-remove="1"]').click();
  await root.locator('[data-todo-row="1"]').waitFor({ state: 'detached' });
  assert.deepEqual(await load(), []);

  await add('保留');
  await add('清掉');
  await root.locator('[data-todo-row="2"]').waitFor();
  await root.locator('[data-todo-row="2"] [data-toggle]').click();
  await root.locator('[data-clear-done]').click();
  await root.locator('[data-todo-row="2"]').waitFor({ state: 'detached' });
  const final = await load();
  assert.equal(final.length, 1);
  assert.deepEqual({ id: final[0].id, text: final[0].text, done: final[0].done },
    { id: '1', text: '保留', done: false });
  assert.deepEqual(errors, []);
  console.log('Go desktop Todos rendered and saved add, toggle, remove, and clear');
} finally {
  await browser.close();
}
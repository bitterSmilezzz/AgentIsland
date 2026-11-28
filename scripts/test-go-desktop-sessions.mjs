import assert from 'node:assert/strict';

const { chromium } = await import(process.env.TEST_BROWSER_MODULE);
const url = new URL(process.env.AGENTISLAND_GO_DESKTOP_URL);
assert.equal(url.hostname, '127.0.0.1');
const expectCommand = (page, command) => page.waitForResponse(response => {
  const request = response.request();
  return request.method() === 'POST' && new URL(request.url()).pathname === '/api/invoke' &&
    request.postDataJSON().cmd === command;
});
const browser = await chromium.launch({ executablePath: process.env.TEST_CHROMIUM_PATH });
try {
  const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  const unavailable = expectCommand(page, 'task_sources');
  await page.goto(new URL('/?shell=workbench', url).href);
  assert.equal((await unavailable).ok(), false);
  const root = page.locator('[data-sessions-root]');
  await root.getByText('来源读取失败，请重试。').waitFor();
  await root.getByRole('button', { name: '读取本机目录' }).click();
  await root.getByText(/本机目录 · 1 个可核验记录/).waitFor();
  const open = root.getByRole('button', { name: /^打开会话.*Codex/ });
  const invoked = expectCommand(page, 'session_catalog_open');
  await open.click();
  const response = await invoked;
  assert.equal(response.ok(), true);
  assert.equal((await response.json()).url, 'codex://threads/11111111-1111-1111-1111-111111111111');
  await root.getByText('已打开对应会话').waitFor();
  console.log('Go desktop opened a verified catalog entry while observed sources were unavailable');
} finally {
  await browser.close();
}

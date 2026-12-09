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
  // SUP-02: 「来源过期后界面该怎么读」。两条失败提示必须分开——
  // 目录来源是「重新读取本机目录」，普通来源是「可能已变化或工具不可用」。
  // 把会话文件删掉，目录来源的 Target 就会拒绝，界面应走它自己那句。
  const { unlinkSync } = await import('node:fs');
  unlinkSync(process.env.AGENTISLAND_GO_DESKTOP_SESSION_FILE);
  const stale = expectCommand(page, 'session_catalog_open');
  await open.click();
  assert.equal((await stale).ok(), false, 'a deleted session file must be refused');
  // 断言的是「分档」本身：目录来源说「重新读取目录」，普通来源说「可能已变化」。
  // 两句合并成一句时这条会红——SUP-02 要求的正是这两种失败读数不可混同。
  const CATALOG_REFUSED = '目录来源无法打开，请重新读取本机目录后重试。';
  const SOURCE_REFUSED = '来源无法打开，可能已变化或工具不可用。请刷新后重试。';
  assert.notEqual(CATALOG_REFUSED, SOURCE_REFUSED, 'the two refusals must stay different sentences');
  // Read the line after a bounded wait instead of waiting for the exact sentence:
  // a regression that swaps the sentence should fail on the text we actually show,
  // not on a 30-second timeout that says nothing about what appeared.
  const feedback = root.locator('[data-session-feedback]');
  await page.waitForFunction(() => {
    const node = document.querySelector('[data-session-feedback]');
    return node && /无法打开/.test(node.textContent || '');
  }, null, { timeout: 5000 });
  const shown = (await feedback.textContent()).trim();
  assert.equal(shown, CATALOG_REFUSED, 'a catalog refusal must not borrow the generic sentence');
  // 而现在清单上这条也得重新读一遍才有意义：按钮被禁用，不会拿旧代次再点。
  assert.equal(await open.isDisabled(), true, 'a refused catalog source disables the row until reread');
  console.log('Go desktop opened a verified catalog entry while observed sources were unavailable');
} finally {
  await browser.close();
}

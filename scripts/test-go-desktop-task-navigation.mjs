import assert from 'node:assert/strict';

const { chromium } = await import(process.env.TEST_BROWSER_MODULE);
const home = new URL(process.env.AGENTISLAND_GO_DESKTOP_URL);
assert.equal(home.hostname, '127.0.0.1');
const browser = await chromium.launch({ executablePath: process.env.TEST_CHROMIUM_PATH });
const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
try {
  const sidebar = await context.newPage();
  await sidebar.goto(new URL('/?shell=sidebar', home).href);
  const reminder = sidebar.getByRole('button', { name: '查看任务：整理发布清单' });
  const navigate = async () => {
    const response = sidebar.waitForResponse(result => {
      if (new URL(result.url()).pathname !== '/api/invoke') return false;
      return result.request().postDataJSON()?.cmd === 'task_show_workbench';
    });
    await reminder.click({ timeout: 7000 });
    assert.equal((await response).status(), 200);
  };
  await navigate();
  const workbench = await context.newPage();
  await workbench.goto(new URL('/?shell=workbench', home).href);
  const detail = workbench.getByRole('region', { name: '任务详情' });
  await detail.waitFor({ timeout: 7000 });
  assert.equal(await detail.getByRole('textbox', { name: '名称', exact: true }).inputValue(), '整理发布清单');

  const todo = workbench.getByRole('button', { name: '待办事项', exact: true });
  await todo.click();
  await detail.waitFor({ state: 'hidden', timeout: 7000 });
  await navigate();
  await detail.waitFor({ timeout: 7000 });
  assert.equal(await detail.getByRole('textbox', { name: '名称', exact: true }).inputValue(), '整理发布清单');
  assert.equal(await sidebar.locator('html.shell-sidebar').count(), 1);
  assert.equal(await sidebar.getByRole('region', { name: '任务详情' }).count(), 0);
  console.log('Task reminder opened the correct detail in both cold and connected workbenches');
} finally {
  await browser.close();
}

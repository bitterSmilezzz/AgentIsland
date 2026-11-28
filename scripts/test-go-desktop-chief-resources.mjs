import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const { chromium } = await import(process.env.TEST_BROWSER_MODULE);
const url = new URL(process.env.AGENTISLAND_GO_DESKTOP_URL);
assert.equal(url.hostname, '127.0.0.1');
const load = async () => JSON.parse(await readFile(process.env.AGENTISLAND_GO_DESKTOP_CHIEF_RESOURCES, 'utf8'));

const browser = await chromium.launch({ executablePath: process.env.TEST_CHROMIUM_PATH });
try {
  const page = await browser.newPage({ viewport: { width: 1280, height: 800 } });
  await page.goto(new URL('/?shell=workbench', url).href);
  await page.getByRole('button', { name: '团队资源配置' }).click();
  await page.getByText('已读取本机配置。').waitFor();
  await page.getByRole('button', { name: '添加配置' }).click();
  const fields = {
    '配置名称': '审查组 <R&D>',
    '角色名称': '审查员',
    '角色所需能力': 'read',
    '声明的角色记忆范围': 'repo',
    '运行时名称': '桌面',
    '运行时支持的能力': 'read',
    '运行时并发上限': '2',
    '模型名称': '演示模型',
    '模型支持的能力': 'read',
    '使用的记忆范围': 'repo',
  };
  for (const [label, value] of Object.entries(fields)) {
    await page.getByLabel(label, { exact: true }).fill(value);
  }
  await page.getByRole('button', { name: '保存配置' }).click();
  await page.getByText(fields['配置名称'], { exact: true }).waitFor();
  const saved = await load();
  assert.equal(saved.revision, 1);
  assert.equal(saved.profiles.length, 1);
  assert.equal(saved.profiles[0].name, fields['配置名称']);

  await page.getByRole('button', { name: '编辑', exact: true }).click();
  const name = page.getByLabel('配置名称', { exact: true });
  await name.fill('保留冲突草稿');
  // The event refreshes the displayed revision while preserving the form.
  const competingWrite = await fetch(new URL('/api/invoke', url), {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({
      cmd: 'chief_resources_save',
      args: { profile: { ...saved.profiles[0], name: '另一版本' }, expectedRevision: saved.revision },
    }),
  });
  assert.equal(competingWrite.status, 200);
  await page.getByText('另一版本', { exact: true }).waitFor();
  await page.getByText(/草稿已保留/).waitFor();
  const save = page.getByRole('button', { name: '保存配置' });
  assert.equal(await name.inputValue(), '保留冲突草稿');
  assert.equal(await save.isDisabled(), true);

  // A write carrying the superseded revision is refused with the structured code.
  const stale = await fetch(new URL('/api/invoke', url), {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({
      cmd: 'chief_resources_save',
      args: { profile: { ...saved.profiles[0], name: '过期草稿' }, expectedRevision: saved.revision },
    }),
  });
  assert.equal(stale.status, 400);
  assert.equal((await stale.json()).code, 'stale_revision');

  await page.getByRole('button', { name: '使用最新版本继续编辑' }).click();
  assert.equal(await name.inputValue(), '保留冲突草稿');
  await save.click();
  await page.getByText('保留冲突草稿', { exact: true }).waitFor();
  assert.equal((await load()).revision, 3);

  await page.getByRole('button', { name: '删除', exact: true }).click();
  await page.getByRole('button', { name: '确认删除' }).click();
  await page.getByText('还没有团队资源配置。').waitFor();
  assert.deepEqual(await load(), { schema_version: 1, revision: 4, profiles: [] });
  console.log('Go desktop resource profiles were created, refreshed by the event stream, refused a stale write, and deleted in Chromium');
} finally {
  await browser.close();
}

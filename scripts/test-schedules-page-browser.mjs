import assert from 'node:assert/strict';
import {createServer} from 'node:http';
import {readFile} from 'node:fs/promises';
import {resolve,extname,dirname} from 'node:path';
import {fileURLToPath} from 'node:url';

// 定时任务页在真浏览器里的一次完整读：命令返回数据 → 页面渲染 → 导航可达。
// 这条用例的存在理由是：纯函数用例证明不了「页面真的挂上了」。
// Without the browser runtime this regression cannot answer either way, and the
// pipeline treats exit 3 as "could not run" rather than "the code is broken".
// Importing the module bare would throw and be read as a failure — the same
// environment would then report failed here and blocked elsewhere.
let chromium;
try {
  ({ chromium } = await import(process.env.TEST_BROWSER_MODULE || 'playwright'));
} catch {
  console.error('Browser prerequisite unavailable; this regression did not run.');
  process.exit(3);
}
if (!chromium || typeof chromium.executablePath !== 'function') {
  console.error('Browser module does not expose the Chromium runtime.');
  process.exit(3);
}
// The package can be installed while its browser binary is not; launching then
// throws "Executable doesn't exist", which reads as a failing regression. Check
// the executable up front so the answer is "could not run", not "code is broken".
try {
  const { accessSync, constants } = await import('node:fs');
  accessSync(process.env.TEST_CHROMIUM_PATH || chromium.executablePath(), constants.X_OK);
} catch {
  console.error('Chromium executable unavailable; this regression did not run.');
  process.exit(3);
}
const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const server = createServer(async (req, res) => {
 try {
  const path = resolve(root, '.' + decodeURIComponent(new URL(req.url, 'http://localhost').pathname));
  if (!path.startsWith(root + '/app/ui/')) throw Error();
  const body = await readFile(path);
  res.writeHead(200, {'content-type': ({'.js': 'text/javascript', '.css': 'text/css', '.html': 'text/html', '.svg': 'image/svg+xml'}[extname(path)] ?? 'application/octet-stream')});
  res.end(body);
 } catch { res.writeHead(404); res.end(); }
});
await new Promise(r => server.listen(0, '127.0.0.1', r));

const browser = await chromium.launch({headless: true, ...(process.env.TEST_CHROMIUM_PATH ? {executablePath: process.env.TEST_CHROMIUM_PATH} : {})});
try {
 for (const scenario of ['with-tasks', 'corrupt', 'empty']) {
  const page = await browser.newPage({viewport: {width: 900, height: 620}});
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.addInitScript(({scenario}) => {
   window.__calls = [];
   window.__TAURI__ = {core: {invoke: async (cmd, arguments0) => {
    if (cmd === 'get_boot_args') return {demo: false, expand: true, route: 'schedules'};
    if (cmd === 'get_settings') return {appearance: 'light', shell_mode: 'workbench', dock_edge: 'top', sample_interval: 2, idle_sample_interval: 5, disabled_agents: [], notification_policy: 'standard'};
    if (cmd === 'get_engine_state') return {snapshots: [], grand_total: {tokens24h: 0, tokens: 0, cost: 0}, latest_event: null};
    if (cmd === 'window_is_visible') return true;
    if (cmd === 'drain_navigation') return [];
    if (cmd === 'tasks_attention_summary') return {revision: 1, total: 0, first: null};
    if (cmd === 'task_sources') return [];
    if (cmd === 'tasks_snapshot') return {revision: 1, projects: [], tasks: [], runs: [], attentions: [], artifacts: []};
    if (cmd === 'schedule_add') { window.__calls.push({cmd, args: arguments0}); return null; }
    if (cmd === 'schedule_remove') { window.__calls.push({cmd, args: arguments0}); return null; }
    if (cmd === 'schedule_set_paused') { window.__calls.push({cmd, args: arguments0}); return null; }
    if (cmd === 'schedule_snapshot') {
     if (scenario === 'corrupt') throw new Error('task store is corrupt: not valid json');
     if (scenario === 'empty') return {schema: 1, now_ms: 0, next_wake_ms: 60000, tasks: []};
     return {schema: 1, now_ms: 0, next_wake_ms: 1800000, tasks: [
      {id: 'nightly', spec: 'Daily { hour: 2, minute: 0 }', state: 'Active', fire_count: 4, missed_count: 0, next_occurrence_ms: 7200000},
     ]};
    }
    return null;
   }}, event: {listen: async () => () => {}}};
  }, {scenario});
  await page.goto('http://127.0.0.1:' + server.address().port + '/app/ui/index.html?shell=workbench');
  await page.waitForSelector('[data-schedules-root][data-page-ready=true]', {timeout: 15000});
  const text = await page.locator('[data-schedules-root]').innerText();
  if (scenario === 'with-tasks') {
   assert.match(text, /每天 02:00/, '任务规格没渲染出来');
   assert.match(text, /已触发 4 次/);
  } else if (scenario === 'corrupt') {
   // 读不出来 ≠ 没配过：这里必须报错，不能显示空列表。
   assert.match(text, /读不出来/, '坏 store 被渲染成了正常状态');
   assert.ok(!/还没有定时任务/.test(text), '坏 store 被当成了空列表');
  } else {
   assert.match(text, /还没有定时任务/);
  }
  assert.equal(errors.length, 0, scenario + ': page errors: ' + errors.join('; '));
  if (scenario === 'with-tasks') {
   // 真点一次「暂停」与一次「删除」：断言命令被调用、参数正确。
   await page.evaluate(() => { window.__calls.length = 0; });
   await page.locator('[data-schedule-pause="nightly"]').click();
   await page.waitForFunction(() => window.__calls.some(call => call.cmd === 'schedule_set_paused'));
   const pauseCall = await page.evaluate(() => window.__calls.find(call => call.cmd === 'schedule_set_paused'));
   assert.deepEqual(pauseCall.args, {id: 'nightly', paused: true}, '暂停命令的参数不对');
   await page.evaluate(() => { window.__calls.length = 0; });
   await page.locator('[data-schedule-remove="nightly"]').click();
   await page.waitForFunction(() => window.__calls.some(call => call.cmd === 'schedule_remove'));
   const removeCall = await page.evaluate(() => window.__calls.find(call => call.cmd === 'schedule_remove'));
   assert.deepEqual(removeCall.args, {id: 'nightly'}, '删除命令的参数不对');
   console.log('PASS: 暂停/删除按钮确实调用了对应命令，参数正确');
   // 一次性任务：真填一个时间再提交，断言命令里的 target_ms 就是用户选的那个。
   await page.evaluate(() => { window.__calls.length = 0; });
   await page.fill('[data-schedule-form] [name="id"]', 'once-job');
   await page.selectOption('[data-schedule-form] [name="kind"]', 'once');
   await page.fill('[data-schedule-form] [name="once_at"]', '2031-05-06T07:08');
   await page.click('[data-schedule-form] button[type="submit"]');
   await page.waitForFunction(() => window.__calls.some(call => call.cmd === 'schedule_add'));
   const addCall = await page.evaluate(() => window.__calls.find(call => call.cmd === 'schedule_add'));
   assert.deepEqual(addCall.args, {
    id: 'once-job',
    spec: {kind: 'once', target_ms: new Date(2031, 4, 6, 7, 8).getTime()},
    overlap: 'skip',
   }, '一次性任务没有使用用户选的时间');
   console.log('PASS: 一次性任务确实把用户选的时间传给了命令');
  }
  console.log('PASS: ' + scenario + ' → ' + text.replace(/\s+/g, ' ').trim().slice(0, 60));
  await page.close();
 }
} finally {
 await browser.close();
 await new Promise(r => server.close(r));
}

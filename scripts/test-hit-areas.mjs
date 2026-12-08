import assert from 'node:assert/strict';
import {createServer} from 'node:http';
import {readFile} from 'node:fs/promises';
import {resolve,extname,dirname} from 'node:path';
import {fileURLToPath} from 'node:url';

// SUP-05 的「热区≠视觉」专项：控件的**可点区域**必须覆盖它**看起来**的那块。
// 只用 getBoundingClientRect 量不出这件事——真正决定点在哪里的，是命中测试。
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
const root=resolve(dirname(fileURLToPath(import.meta.url)),'..');
const server=createServer(async(req,res)=>{
 try {
  const path=resolve(root,'.'+decodeURIComponent(new URL(req.url,'http://localhost').pathname));
  if(!path.startsWith(root+'/app/ui/'))throw Error();
  const body=await readFile(path);
  res.writeHead(200,{'content-type':({'.js':'text/javascript','.css':'text/css','.html':'text/html','.svg':'image/svg+xml'}[extname(path)]??'application/octet-stream')});res.end(body);
 }catch{res.writeHead(404);res.end();}
});
await new Promise(r=>server.listen(0,'127.0.0.1',r));

const probe = () => {
 // 只看**完整落在视口内**的控件：被滚动裁掉一半的控件，命中测试自然落空，
 // 那不是「热区小于视觉」，是「它有一半不在屏幕上」。
 const visible = el => {
  const r = el.getBoundingClientRect();
  if (r.width < 1 || r.height < 1) return null;
  const style = getComputedStyle(el);
  if (style.visibility === 'hidden' || style.display === 'none' || Number(style.opacity) === 0) return null;
  if (r.left < 0 || r.top < 0 || r.right > innerWidth || r.bottom > innerHeight) return null;
  return r;
 };
 const name = el => el.getAttribute('data-test') || el.getAttribute('data-action') ||
  el.getAttribute('aria-label') || el.textContent.trim().slice(0, 24) || el.tagName.toLowerCase();
 const controls = [...document.querySelectorAll('button, [role="button"], a[href], input, select, textarea')]
  .map(el => ({el, r: visible(el)}))
  .filter(item => item.r && !item.el.disabled);
 const misses = [];
 for (const {el, r} of controls) {
  // 中心 + 四个内缩 2px 的角：视觉框的每条边界都应当能点到它自己。
  // 采样点用「中心 + 四条边的中点」，不用四角：圆角控件的角本来就不在
  // 它的可视形状里，把角算进来会把 border-radius 误报成「热区小于视觉」。
  const points = [
   [r.left + r.width / 2, r.top + r.height / 2],
   [r.left + r.width / 2, r.top + 2],
   [r.left + r.width / 2, r.bottom - 2],
   [r.left + 2, r.top + r.height / 2],
   [r.right - 2, r.top + r.height / 2],
  ];
  for (const [x, y] of points) {
   const hit = document.elementFromPoint(x, y);
   if (hit === el || el.contains(hit)) continue;
   misses.push({
    control: name(el),
    at: [Math.round(x), Math.round(y)],
    hit: hit ? (hit.getAttribute('data-test') || hit.tagName.toLowerCase() + '.' + (hit.className || '')) : 'null',
   });
  }
 }
 const overlaps = [];
 for (let i = 0; i < controls.length; i += 1) {
  for (let j = i + 1; j < controls.length; j += 1) {
   const a = controls[i].r, b = controls[j].r;
   if (controls[i].el.contains(controls[j].el) || controls[j].el.contains(controls[i].el)) continue;
   const w = Math.min(a.right, b.right) - Math.max(a.left, b.left);
   const h = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top);
   if (w > 1 && h > 1) overlaps.push({a: name(controls[i].el), b: name(controls[j].el), overlap: [Math.round(w), Math.round(h)]});
  }
 }
 return {count: controls.length, misses, overlaps};
};

const browser = await chromium.launch({headless: true, ...(process.env.TEST_CHROMIUM_PATH ? {executablePath: process.env.TEST_CHROMIUM_PATH} : {})});
try {
 for (const shell of ['island', 'workbench']) {
  const page = await browser.newPage({viewport: {width: 900, height: 620}});
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.addInitScript(({shell}) => {
   window.__TAURI__ = {core: {invoke: async cmd => {
    if (cmd === 'get_boot_args') return {demo: false, expand: shell === 'workbench', route: 'sessions'};
    if (cmd === 'get_settings') return {appearance: 'light', shell_mode: shell, dock_edge: 'top', sample_interval: 2, idle_sample_interval: 5, disabled_agents: [], notification_policy: 'standard'};
    if (cmd === 'get_engine_state') return {snapshots: [], grand_total: {tokens24h: 0, tokens: 0, cost: 0}, latest_event: null};
    if (cmd === 'window_is_visible') return true;
    if (cmd === 'drain_navigation') return [];
    if (cmd === 'tasks_attention_summary') return {revision: 1, total: 0, first: null};
    if (cmd === 'task_sources') return [];
    if (cmd === 'tasks_snapshot') return {revision: 1, projects: [], tasks: [], runs: [], attentions: [], artifacts: []};
    return null;
   }}, event: {listen: async () => () => {}}};
  }, {shell});
  await page.goto(`http://127.0.0.1:${server.address().port}/app/ui/index.html?shell=${shell}`);
  // 不等某一个具体页面的 ready 标记：不同 shell 渲染的页面不同（data-page-ready
  // 由各页自己设置）。这里只要求「至少出现一个可点控件」，再让它稳定一下。
  await page.waitForFunction(
    () => document.querySelectorAll('button, [role="button"], a[href]').length > 0,
    {timeout: 15000}
  );
  await page.waitForTimeout(300);
  const report = await page.evaluate(probe);
  assert.ok(report.count > 0, shell + ': 没有找到任何可点控件，断言没有意义');
  assert.deepEqual(report.misses, [], shell + ': 控件的视觉框有点不到自己的地方（热区小于视觉）');
  assert.deepEqual(report.overlaps, [], shell + ': 两个控件的可点区域互相重叠，点击会被其中一个吃掉');
  assert.equal(errors.length, 0, shell + ': page errors: ' + errors.join('; '));
  if (shell === 'workbench') {
   // 反例：把控件的命中关掉，探针必须报出「点不到自己」。
   // 没有这一半，上面那句 PASS 只是一句「跑了没报错」。
   await page.addStyleTag({content: 'button, [role="button"], a[href] { pointer-events: none !important; }'});
   const mutated = await page.evaluate(probe);
   assert.ok(mutated.misses.length > 0, '命中被关掉后探针仍然没报失败——断言没有牙齿');
  }
  console.log(`PASS: ${shell} 的 ${report.count} 个可点控件，视觉框全部可命中且互不重叠`);
  await page.close();
 }
} finally {
 await browser.close();
 await new Promise(r => server.close(r));
}

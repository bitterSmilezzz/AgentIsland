import assert from 'node:assert/strict';
import {createServer} from 'node:http';
import {readFile} from 'node:fs/promises';
import {resolve,extname,dirname} from 'node:path';
import {fileURLToPath} from 'node:url';

// 布局溢出专项：页面不许横向滚动，文字不许被推出视口。
// 这类缺陷在宽屏上看不出来，只有在窄窗口下才暴露——而窄窗口恰恰是常驻小窗的常态。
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

const probe = () => {
 const doc = document.documentElement;
 const pageOverflow = doc.scrollWidth - doc.clientWidth;
 const pushed = [];
 let textCount = 0;
 for (const element of document.querySelectorAll('body *')) {
  if (element.closest('[aria-hidden="true"]')) continue;
  const ownText = [...element.childNodes]
   .filter(node => node.nodeType === Node.TEXT_NODE)
   .map(node => node.textContent.trim())
   .join('');
  if (!ownText) continue;
  textCount += 1;
  const style = getComputedStyle(element);
  if (style.visibility === 'hidden' || style.display === 'none' || Number(style.opacity) === 0) continue;
  const rect = element.getBoundingClientRect();
  const clippedByBox = element.scrollWidth - element.clientWidth > 1 &&
   (style.overflowX === 'hidden' || style.overflowX === 'clip');
  if (rect.right > innerWidth + 1 || rect.left < -1 || clippedByBox) {
   pushed.push({
    element: element.getAttribute('data-test') || element.className || element.tagName.toLowerCase(),
    text: ownText.slice(0, 24),
    right: Math.round(rect.right),
    width: Math.round(rect.width),
    clippedByBox,
   });
  }
 }
 return {pageOverflow, pushed, textCount};
};

const browser = await chromium.launch({headless: true, ...(process.env.TEST_CHROMIUM_PATH ? {executablePath: process.env.TEST_CHROMIUM_PATH} : {})});
try {
 for (const size of [{width: 900, height: 620}, {width: 720, height: 560}, {width: 1280, height: 800}]) {
  const page = await browser.newPage({viewport: size});
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  await page.addInitScript(() => {
   window.__TAURI__ = {core: {invoke: async cmd => {
    if (cmd === 'get_boot_args') return {demo: false, expand: true, route: 'sessions'};
    if (cmd === 'get_settings') return {appearance: 'light', shell_mode: 'workbench', dock_edge: 'top', sample_interval: 2, idle_sample_interval: 5, disabled_agents: [], notification_policy: 'standard'};
    if (cmd === 'get_engine_state') return {snapshots: [], grand_total: {tokens24h: 0, tokens: 0, cost: 0}, latest_event: null};
    if (cmd === 'window_is_visible') return true;
    if (cmd === 'drain_navigation') return [];
    if (cmd === 'tasks_attention_summary') return {revision: 1, total: 0, first: null};
    if (cmd === 'task_sources') return [];
    if (cmd === 'tasks_snapshot') return {revision: 1, projects: [], tasks: [], runs: [], attentions: [], artifacts: []};
    return null;
   }}, event: {listen: async () => () => {}}};
  });
  await page.goto('http://127.0.0.1:' + server.address().port + '/app/ui/index.html?shell=workbench');
  await page.waitForFunction(() => document.querySelectorAll('body *').length > 30, {timeout: 15000});
  await page.waitForTimeout(300);
  const report = await page.evaluate(probe);
  assert.ok(report.textCount >= 20, size.width + 'px 宽：只检查到 ' + report.textCount + ' 段文字，断言太虚');
  assert.ok(report.pageOverflow <= 1, size.width + 'px 宽：页面横向溢出了 ' + report.pageOverflow + 'px');
  assert.deepEqual(report.pushed, [], size.width + 'px 宽：有文字被推出视口或被裁掉：' + JSON.stringify(report.pushed.slice(0, 8), null, 1));
  assert.equal(errors.length, 0, size.width + 'px 宽 page errors: ' + errors.join('; '));

  if (size.width === 720) {
   // 反例：塞一个比视口还宽的文字块，探针必须报溢出。
   await page.evaluate(() => {
    const marker = document.createElement('div');
    marker.id = 'overflow-marker';
    marker.style.width = '2000px';
    marker.textContent = 'synthetic overflow marker';
    document.body.appendChild(marker);
   });
   const mutated = await page.evaluate(probe);
   assert.ok(mutated.pageOverflow > 1 || mutated.pushed.length > 0, '塞进超宽文字后探针仍没报溢出——断言没有牙齿');
  }
  console.log('PASS: ' + size.width + 'x' + size.height + ' 无横向溢出、无文字被推出视口（检查 ' + report.textCount + ' 段文字）');
  await page.close();
 }
} finally {
 await browser.close();
 await new Promise(r => server.close(r));
}

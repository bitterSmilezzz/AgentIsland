import assert from 'node:assert/strict';
import {createServer} from 'node:http';
import {readFile} from 'node:fs/promises';
import {resolve,extname,dirname} from 'node:path';
import {fileURLToPath} from 'node:url';

// 焦点可见专项：键盘用户必须看得见自己在哪。
// 只测「Tab 能到」不够（那由 sup05.keyboard 管）——这里测**到的那一刻有没有环**。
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

const audit = async page => {
 const seen = [];
 for (let step = 0; step < 24; step += 1) {
  await page.keyboard.press('Tab');
  const stop = await page.evaluate(() => {
   const active = document.activeElement;
   if (!active || active === document.body) return {id: null};
   const style = getComputedStyle(active);
   const outlineWidth = Number.parseFloat(style.outlineWidth) || 0;
   const shadow = style.boxShadow && style.boxShadow !== 'none' ? style.boxShadow : '';
   const shadowLengths = shadow.match(/(-?[0-9.]+px)/g) || [];
   const rect = active.getBoundingClientRect();
   return {
    id: active.getAttribute('data-test') || active.getAttribute('data-action') ||
        active.getAttribute('aria-label') || (active.textContent || '').trim().slice(0, 20) || active.tagName.toLowerCase(),
    outline: style.outlineStyle + ' ' + outlineWidth + 'px ' + style.outlineColor,
    outlineVisible: style.outlineStyle !== 'none' && outlineWidth >= 1,
    shadow,
    shadowVisible: shadowLengths.length >= 3 && shadowLengths.some(length => Number.parseFloat(length) !== 0),
    inViewport: rect.width > 0 && rect.height > 0 && rect.top < innerHeight && rect.bottom > 0,
   };
  });
  if (!stop.id) break;
  seen.push(stop);
 }
 return seen;
};

const browser = await chromium.launch({headless: true, ...(process.env.TEST_CHROMIUM_PATH ? {executablePath: process.env.TEST_CHROMIUM_PATH} : {})});
try {
 const page = await browser.newPage({viewport: {width: 900, height: 620}});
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
 // 先按一次 Tab 让浏览器进入「键盘交互」模式：:focus-visible 才会命中。
 const stops = await audit(page);
 assert.ok(stops.length >= 4, '只走到 ' + stops.length + ' 个焦点停靠点，断言太虚');
 const blind = stops.filter(stop => !stop.outlineVisible && !stop.shadowVisible);
 assert.deepEqual(blind, [], '有焦点停靠点没有任何可见的环：' + JSON.stringify(blind, null, 1));
 const offscreen = stops.filter(stop => !stop.inViewport);
 assert.deepEqual(offscreen, [], '焦点落在视口外：' + JSON.stringify(offscreen, null, 1));
 assert.equal(errors.length, 0, 'page errors: ' + errors.join('; '));

 // 反例：把环全部拿掉，探针必须报出来。
 await page.addStyleTag({content: '*:focus-visible { outline: none !important; box-shadow: none !important; }'});
 const mutated = await audit(page);
 const mutatedBlind = mutated.filter(stop => !stop.outlineVisible && !stop.shadowVisible);
 assert.ok(mutated.length > 0 && mutatedBlind.length > 0, '把环拿掉后探针仍没报失败——断言没有牙齿');
 console.log('PASS: 工作台 ' + stops.length + ' 个焦点停靠点全部有可见环且在视口内（反例报出 ' + mutatedBlind.length + ' 处无环）');
 await page.close();
} finally {
 await browser.close();
 await new Promise(r => server.close(r));
}

import assert from 'node:assert/strict';
import {createServer} from 'node:http';
import {readFile} from 'node:fs/promises';
import {resolve,extname,dirname} from 'node:path';
import {fileURLToPath} from 'node:url';

// 文字对比度专项：WCAG AA 阈值，全部由 computed style 算出，不截图、不猜。
// 不测「真实 vibrancy 背后的模糊背景」——无头环境量不到，这一点写在文档里。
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
 const parse = text => {
  const m = text.match(/rgba?\(([^)]+)\)/);
  if (!m) return null;
  const parts = m[1].split(/[,/]/).map(part => Number(part.trim()));
  return {r: parts[0], g: parts[1], b: parts[2], a: parts.length > 3 ? parts[3] : 1};
 };
 const over = (fg, bg) => ({
  r: fg.r * fg.a + bg.r * (1 - fg.a),
  g: fg.g * fg.a + bg.g * (1 - fg.a),
  b: fg.b * fg.a + bg.b * (1 - fg.a),
  a: 1,
 });
 const luminance = color => {
  const channel = value => {
   const scaled = value / 255;
   return scaled <= 0.03928 ? scaled / 12.92 : ((scaled + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * channel(color.r) + 0.7152 * channel(color.g) + 0.0722 * channel(color.b);
 };
 const contrast = (a, b) => {
  const la = luminance(a), lb = luminance(b);
  const [light, dark] = la >= lb ? [la, lb] : [lb, la];
  return (light + 0.05) / (dark + 0.05);
 };
 const opaqueBackground = element => {
  let node = element;
  while (node && node !== document.documentElement) {
   const color = parse(getComputedStyle(node).backgroundColor);
   if (color && color.a >= 0.95) return color;
   if (color && color.a > 0) return over(color, {r: 255, g: 255, b: 255, a: 1});
   node = node.parentElement;
  }
  return {r: 255, g: 255, b: 255, a: 1};
 };
 const labelOf = element => element.getAttribute('data-test') || element.getAttribute('data-action') ||
  element.className || element.tagName.toLowerCase();
 const failures = [];
 let textCount = 0;
 const skipped = {disabled: 0, hidden: 0, empty: 0};
 for (const element of document.querySelectorAll('body *')) {
  if (element.closest('[aria-hidden="true"]')) continue;
  const ownText = [...element.childNodes]
   .filter(node => node.nodeType === Node.TEXT_NODE)
   .map(node => node.textContent.trim())
   .join('');
  if (!ownText) { continue; }
  textCount += 1;
  const style = getComputedStyle(element);
  if (style.visibility === 'hidden' || style.display === 'none' || Number(style.opacity) === 0) {
   skipped.hidden += 1;
   continue;
  }
  const rect = element.getBoundingClientRect();
  if (rect.width < 1 || rect.height < 1) { skipped.hidden += 1; continue; }
  // WCAG 明确豁免被禁用控件的文字。
  if (element.closest('[disabled], [aria-disabled="true"]')) { skipped.disabled += 1; continue; }
  const fg = parse(style.color);
  if (!fg) { skipped.empty += 1; continue; }
  const bg = opaqueBackground(element);
  const ratio = contrast(over(fg, bg), bg);
  const size = Number.parseFloat(style.fontSize) || 16;
  const bold = (Number.parseInt(style.fontWeight, 10) || 400) >= 700;
  const large = size >= 18.66 || (bold && size >= 14);
  const threshold = large ? 3 : 4.5;
  if (ratio < threshold - 0.005) {
   failures.push({
    element: labelOf(element),
    text: ownText.slice(0, 24),
    ratio: Math.round(ratio * 100) / 100,
    threshold,
    fontSize: Math.round(size * 10) / 10,
   });
  }
 }
 return {checked: document.querySelectorAll('body *').length, textCount, failures, skipped};
};

const browser = await chromium.launch({headless: true, ...(process.env.TEST_CHROMIUM_PATH ? {executablePath: process.env.TEST_CHROMIUM_PATH} : {})});
try {
 for (const shell of ['workbench']) {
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
  await page.waitForFunction(() => document.querySelectorAll('body *').length > 30, {timeout: 15000});
  await page.waitForTimeout(300);
  const report = await page.evaluate(probe);
  assert.ok(report.textCount >= 10, shell + ': 只检查到 ' + report.textCount + ' 段文字，断言太虚');
  // 容差曾是 <= 6，没有任何出处：实测 42 段文字里失败数是 0，那个 6 只是让「最多 6 处不达标」也能 PASS，而 PASS 那行仍打印「全部达标」——两句话互相矛盾。WCAG AA 是逐条判据，不是配额，所以这里是 0。
  assert.equal(report.failures.length, 0, shell + ': 对比度未达标 ' + report.failures.length + ' 处：' + JSON.stringify(report.failures.slice(0, 12), null, 1));
  assert.equal(errors.length, 0, shell + ': page errors: ' + errors.join('; '));
  // 反例：把文字刷成接近白色，白底上必然不达标。探针必须报出来——
  // 否则这句 PASS 只证明「跑了没报错」。
  await page.addStyleTag({content: 'body * { color: rgb(250, 250, 250) !important; }'});
  await page.waitForTimeout(50);
  const mutated = await page.evaluate(probe);
  assert.ok(mutated.failures.length > 0, '把文字刷成近白后探针仍没报失败——断言没有牙齿');
  console.log(`PASS: ${shell} 文字对比度全部达标（遍历 ${report.checked} 个元素，检查 ${report.textCount} 段文字，跳过 hidden ${report.skipped.hidden} / disabled ${report.skipped.disabled}；反例报出 ${mutated.failures.length} 处）`);
  await page.close();
 }
} finally {
 await browser.close();
 await new Promise(r => server.close(r));
}

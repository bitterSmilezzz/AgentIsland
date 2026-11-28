import assert from 'node:assert/strict';

// 定时任务页的纯函数用例（不起浏览器）：规格渲染与「读不出来 ≠ 没配过」。
const {specLabel, schedulesRowsHtml} = await import('../app/ui/js/schedules-page.js');

assert.equal(specLabel('Hourly { minute: 30 }'), '每小时第 30 分');
assert.equal(specLabel('Daily { hour: 9, minute: 5 }'), '每天 09:05');
assert.equal(specLabel('Weekly { weekday: 1, hour: 9, minute: 0 }'), '每周一 09:00');
assert.equal(specLabel('Weekly { weekday: 7, hour: 23, minute: 59 }'), '每周日 23:59');
// 认不出的形态必须原样显示：猜一个排期比不显示更误导人。
assert.equal(specLabel('Monthly { day: 1 }'), 'Monthly { day: 1 }');
assert.equal(specLabel(undefined), '未知排期');

const empty = schedulesRowsHtml({tasks: []});
assert.match(empty, /还没有定时任务/);
assert.match(empty, /下面的表单/, '空态要指向新建表单，否则用户不知道下一步做什么');

const html = schedulesRowsHtml({tasks: [{
  id: 'nightly', spec: 'Daily { hour: 2, minute: 0 }', state: 'Paused',
  fire_count: 3, missed_count: 1, next_occurrence_ms: null,
}]});
assert.match(html, /每天 02:00/);
assert.match(html, /已暂停/);
assert.match(html, /已触发 3 次/);
assert.match(html, /错过 1 次/);
assert.match(html, /下次 无/);

const ended = schedulesRowsHtml({tasks: [{
  id: 'one-shot', spec: 'Once { target_ms: 0 }', state: 'Finished',
  fire_count: 1, missed_count: 0, next_occurrence_ms: null,
}]});
assert.match(ended, /排期已结束/);
assert.doesNotMatch(ended, /已完成|执行成功/);

// 注入面：任务 id 与规格都来自磁盘文件，必须转义。
const injected = schedulesRowsHtml({tasks: [{
  id: '<img src=x onerror=alert(1)>', spec: '<script>bad()</script>', state: 'Active',
  fire_count: 0, missed_count: 0, next_occurrence_ms: 0,
}]});
assert.ok(!injected.includes('<img'), 'id 没被转义');
assert.ok(!injected.includes('<script>'), '规格没被转义');
assert.match(injected, /&lt;img/);

console.log('PASS: 定时任务页的规格渲染、空态文案与转义都符合预期');

// 表单 → 命令参数：kind 决定哪些字段有意义，其余一律不传。
const {requestFromForm} = await import('../app/ui/js/schedules-page.js');
assert.deepEqual(requestFromForm({id: 'a', kind: 'hourly', minute: '30', hour: '9', weekday: '1', overlap: 'skip'}),
  {id: 'a', spec: {kind: 'hourly', minute: 30}, overlap: 'skip'}, 'hourly 不该带上 hour/weekday');
assert.deepEqual(requestFromForm({id: 'b', kind: 'daily', minute: '5', hour: '9', weekday: '1', overlap: 'queue'}),
  {id: 'b', spec: {kind: 'daily', hour: 9, minute: 5}, overlap: 'queue'}, 'daily 不该带上 weekday');
assert.deepEqual(requestFromForm({id: 'c', kind: 'weekly', minute: '0', hour: '9', weekday: '3', overlap: 'replace'}),
  {id: 'c', spec: {kind: 'weekly', weekday: 3, hour: 9, minute: 0}, overlap: 'replace'});
// 一次性任务必须用用户选的时间：界面不能替用户决定「一分钟后就跑」。
const once = requestFromForm({id: 'd', kind: 'once', once_at: '2026-03-04T07:05', overlap: 'skip'}, 1000);
assert.deepEqual(once.spec, {kind: 'once', target_ms: new Date(2026, 2, 4, 7, 5).getTime()},
  'once 应使用表单里的本地时间');
for (const bad of ['', 'not-a-time', '2026-03-04T07:05']) {
  const past = bad === '2026-03-04T07:05' ? Date.parse('2030-01-01T00:00:00Z') : 1000;
  assert.throws(() => requestFromForm({id: 'e', kind: 'once', once_at: bad, overlap: 'skip'}, past),
    /一次性任务/, '缺少或已过去的一次性时间必须报错而不是猜一个：' + JSON.stringify(bad));
}

// 每行必须有暂停与删除两个动作，且按钮上带的是任务 id。
const withActions = schedulesRowsHtml({tasks: [{id: 'job', spec: 'Hourly { minute: 0 }', state: 'Active', fire_count: 0, missed_count: 0, next_occurrence_ms: null}]});
assert.match(withActions, /data-schedule-pause="job"/);
assert.match(withActions, /data-schedule-remove="job"/);
assert.match(withActions, />暂停</);
const pausedRow = schedulesRowsHtml({tasks: [{id: 'job', spec: 'Hourly { minute: 0 }', state: 'Paused', fire_count: 0, missed_count: 0, next_occurrence_ms: null}]});
assert.match(pausedRow, />恢复</, '已暂停的任务按钮应当显示「恢复」');

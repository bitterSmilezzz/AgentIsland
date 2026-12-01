import assert from 'node:assert/strict';
import { gatewayLedgerHtml } from '../app/ui/js/gateway-ledger.js';

// 未配置：没有测量过，措辞不能出现任何数字。
const off = gatewayLedgerHtml({ configured: false });
assert.match(off, /未接入/);
assert.match(off, /填写状态目录/);
assert.doesNotMatch(off, /0 条|0 tokens|<table/, 'a disconnected gateway has no readings to show');
assert.doesNotMatch(off, /<details[^>]* open/, 'starts collapsed');

// 已配置但读不到：必须给出原因，且不冒充零。
const broken = gatewayLedgerHtml({ configured: true, dir: '/tmp/x', reason: 'no journal under the configured directory' });
assert.match(broken, /待核对/);
assert.match(broken, /未能读取网关账本/);
assert.match(broken, /no journal under the configured directory/);
assert.doesNotMatch(broken, /暂无记录|<table/, 'an unreadable journal is not an empty one');

// 已配置且可读：数字来自账本，且各自带口径。
const ok = { configured: true, dir: '/var/state', entries: 3, requests: 1, attempts: 2, unlinked: 1 };
const html = gatewayLedgerHtml(ok);
assert.match(html, /已接入 · 3 条记录/);
assert.match(html, /已记录请求<\/td><td>1<\/td><td>按 RequestID 去重/);
assert.match(html, /上游尝试<\/td><td>2<\/td>/);
assert.match(html, /无法归组的历史记录<\/td><td>1<\/td>/);
assert.match(html, /账本条目总数<\/td><td>3<\/td>/);
assert.match(html, /网关账本中保留的记录/);

// 已配置、可读、但账本为空：这是「接入成功且暂无记录」，不是「未接入」。
const empty = gatewayLedgerHtml({ configured: true, dir: '/var/state', entries: 0, requests: 0, attempts: 0, unlinked: 0 });
assert.match(empty, /已接入 · 暂无记录/);
assert.match(empty, /账本里还没有任何记录/);
assert.doesNotMatch(empty, /未接入/);

// 拒绝形状不对的载荷：计数缺失、负数、entries < requests 都不可当作已读。
for (const bad of [
  { configured: true, dir: '/v', entries: 1, requests: 2, attempts: 2, unlinked: 0 },
  { configured: true, dir: '/v', entries: -1, requests: 0, attempts: 0, unlinked: 0 },
  { configured: true, dir: '/v', entries: 1 },
  { configured: true, entries: 3, requests: 1, attempts: 3, unlinked: 1 },
  null,
  {},
  { configured: true, dir: '/v', entries: 1.5, requests: 1, attempts: 1, unlinked: 0 },
]) {
  assert.match(gatewayLedgerHtml(bad), /待核对/, JSON.stringify(bad));
}
assert.match(gatewayLedgerHtml({ configured: true, dir: '/v', entries: 2, requests: 1, attempts: 1, unlinked: 0, reason: 'stale' }), /待核对/,
  'a stale reason must not be ignored');

// 转义：目录与原因都可能来自用户输入。
const hostile = { configured: true, dir: '<img src=x onerror=1>', entries: 1, requests: 1, attempts: 1, unlinked: 0, reason: '' };
assert.doesNotMatch(gatewayLedgerHtml(hostile), /<img/);
assert.match(gatewayLedgerHtml(hostile), /&lt;img/);
const hostileReason = { configured: true, dir: '/v', reason: '<script>alert(1)</script>' };
assert.doesNotMatch(gatewayLedgerHtml(hostileReason), /<script/);

console.log('PASS: gateway ledger keeps not-configured, unreadable and empty apart, counts carry their basis, hostile paths escape');

const withAccounts = gatewayLedgerHtml({ configured: true, dir: '/var/state', entries: 2, requests: 1, attempts: 1, unlinked: 0, accounts: [{ name: 'team-a', records: 2 }] });
assert.match(withAccounts, /账号分组/);
assert.match(withAccounts, /team-a<\/td><td>2/);
console.log('gateway-ledger accounts ok');

const models = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 2, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [{ name: 'm', records: 2 }] });
assert.match(models, /模型分组/);
assert.match(models, />m<\/td><td>2/);

const hostileBreakdown = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [{ name: 'bad', records: -1 }], models: [] });
assert.match(hostileBreakdown, /待核对/, 'malformed breakdown must not show numbers');

const billingOff = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [], billing_configured: false });
assert.match(billingOff, /未配置网关配置文件/, 'no config means no money figures');
assert.doesNotMatch(billingOff, /微单位/, 'must not invent zero spend');

const billingOk = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [],
  billing_configured: true, bill: { complete: true, unpriced: 0, interrupted: 0, micro_unit: '1e-6 USD', tokens: [{ token: 'local', requests: 1, micro: 1000000 }] } });
assert.match(billingOk, /费用分组/);
assert.match(billingOk, /1e-6 USD/);

const billingBad = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [], billing_configured: true, billing_reason: '配置文件无法加载' });
assert.match(billingBad, /无法计价/, 'a broken price table must not show numbers');
assert.doesNotMatch(billingBad, /费用分组/);

const grouped = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [],
  billing_configured: true, bill: { complete: true, unpriced: 0, interrupted: 0, micro_unit: '1e-6 USD',
    tokens: [{ token: 'local', requests: 1, micro: 1000000 }],
    accounts: [{ name: 'team-a', requests: 1, unpriced: 0, micro: 1000000 }],
    projects: [{ name: 'p1', requests: 1, unpriced: 0, micro: 1000000 }] } });
assert.match(grouped, /按账号计费/, 'account totals must be visible');
assert.match(grouped, /team-a<\/td><td>1<\/td><td>1000000/);
assert.match(grouped, /按项目计费/);
assert.match(grouped, /p1<\/td><td>1<\/td><td>1000000/);

const noGroups = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [],
  billing_configured: true, bill: { complete: true, unpriced: 0, interrupted: 0, micro_unit: '1e-6 USD', tokens: [], accounts: [{ name: 'bad', micro: -1 }], projects: [] } });
assert.doesNotMatch(noGroups, /按账号计费/, 'a malformed group must not render');
assert.match(noGroups, /没有可计价的记录/);

const modelBill = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [],
  billing_configured: true, bill: { complete: true, unpriced: 0, interrupted: 0, micro_unit: '1e-6 USD', tokens: [],
    accounts: [], projects: [], models: [{ name: 'm', requests: 1, unpriced: 0, micro: 1000000 }] } });
assert.match(modelBill, /按模型计费/, 'model totals must be visible');
assert.match(modelBill, />m<\/td><td>1<\/td><td>1000000/);
assert.doesNotMatch(modelBill, /没有可计价的记录/, 'a model-only bill still has figures');

const negRequests = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [],
  billing_configured: true, bill: { complete: true, unpriced: 0, interrupted: 0, micro_unit: '1e-6 USD', tokens: [],
    accounts: [], projects: [], models: [{ name: 'm', requests: -3, unpriced: 0, micro: 100 }] } });
assert.doesNotMatch(negRequests, /按模型计费/, 'a negative request count is malformed, not a table row');

const keyNames = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [{ name: 'a', records: 1 }], models: [] });
assert.match(keyNames, /账号分组/, 'the breakdown row must render');
assert.doesNotMatch(keyNames, /undefined/, 'a missing count field must not be rendered as a number');

// --- declared allowances -----------------------------------------------------
// An allowance is measured in tokens, so it needs no price table. The two
// views must therefore be able to disagree: quotas shown while pricing fails.
const quotaRows = [
  { scope: 'token', name: 'local', used: 40, limit: 100 },
  { scope: 'group', name: 'team', used: 200, limit: 200 },
  { scope: 'route', name: 'm', used: 0, limit: 300 },
];
const quotaView = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 2, requests: 1, attempts: 2, unlinked: 0,
  accounts: [], models: [], quotas: quotaRows, billing_configured: false });
assert.match(quotaView, /已用 token/, 'declared allowances must be shown');
assert.match(quotaView, /令牌<\/td><td>local<\/td><td>40<\/td><td>100/, 'a token allowance is rendered with usage and limit');
assert.match(quotaView, /令牌组<\/td><td>team<\/td><td>200<\/td><td>200/, 'a spent group allowance is still a row, not a refusal');
assert.match(quotaView, /路由<\/td><td>m<\/td><td>0<\/td><td>300/, 'zero usage is a real reading');
assert.match(quotaView, /未配置网关配置文件/, 'no config still means no money');
assert.doesNotMatch(quotaView, /微单位/, 'quota numbers must not be dressed as money');

const quotaBad = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [],
  quotas: [
    { scope: 'token', name: 'neg', used: -1, limit: 10 },
    { scope: 'token', name: 'zerocap', used: 0, limit: 0 },
    { scope: 'token', name: 'floaty', used: 1.5, limit: 10 },
    { scope: 'nope', name: 'unknown-scope', used: 1, limit: 10 },
    { scope: 'route', name: '', used: 1, limit: 10 },
  ], billing_configured: false });
assert.doesNotMatch(quotaBad, /已用 token/, 'a malformed allowance must not render');
assert.doesNotMatch(quotaBad, /neg|zerocap|floaty|unknown-scope/, 'malformed rows must not leak names');

const quotaSurvivesPricingFailure = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [],
  quotas: [{ scope: 'route', name: 'm', used: 5, limit: 9 }], billing_configured: true, billing_reason: '价目表无法用于当前账本' });
assert.match(quotaSurvivesPricingFailure, /已用 token/, 'a broken price table must not take the allowances down');
assert.match(quotaSurvivesPricingFailure, /无法计价/, 'the pricing failure is still stated');

const quotaHostile = gatewayLedgerHtml({ configured: true, dir: '/x', entries: 1, requests: 1, attempts: 1, unlinked: 0, accounts: [], models: [],
  quotas: [{ scope: 'token', name: '<img src=x onerror=1>', used: 1, limit: 2 }], billing_configured: false });
assert.doesNotMatch(quotaHostile, /<img/, 'a quota name is data, not markup');

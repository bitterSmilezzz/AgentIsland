import assert from 'node:assert/strict';
import { agentNextStep, healthReason } from '../app/ui/js/agent-actions.js';
const exact={exactSession:true,hint:'对应会话'};
assert.deepEqual(agentNextStep({level:'attention',current_action:'批准执行测试'},exact),{kind:'待确认',detail:'批准执行测试',action:'去确认',hint:'对应会话'});
assert.equal(agentNextStep({level:'completed'},exact).action,'查看结果');
assert.equal(agentNextStep({level:'attention'},{exactSession:false,hint:'只打开应用'}).action,'打开工具');
assert.equal(agentNextStep({level:'idle',health:{grade:'partial',issues:[]}},exact),null,'missing observation is not an actionable fault');
assert.equal(healthReason({health:{issues:['CPU 负荷较高 (65.0%)']}}).label,'CPU 偏高');
// BUG-032：内存增长改由结构化字段驱动。
// 原来这里用手工编造的 issues 措辞断言「内存增长」，只证明字符串包含能用、
// 没走真实链路；而 Go 侧 EvaluateHealth 当年根本产不出该措辞，分支永远不可达。
const growthEvidence = { kind: 'memory_growth', growing: true, windowSeconds: 600,
  deltaBytes: 1073741824, currentBytes: 4294967296,
  text: '10 分钟 0 秒 内增长 1 GiB，当前占用 4 GiB。这是资源趋势提醒，不证明泄漏' };
assert.equal(healthReason({ memory_growth: growthEvidence }).label, '内存增长');
assert.equal(healthReason({ memory_growth: growthEvidence }).detail, growthEvidence.text,
  'the detail must be the evidence text, not a re-derived sentence');
assert.equal(healthReason({ memory_growth: { ...growthEvidence, growing: false } }), null,
  'a non-growing verdict is not a reason');
assert.notEqual(healthReason({ health: { issues: ['内存连续增长：10 分钟增加 1G'] } }).label, '内存增长',
  'wording alone must no longer raise the memory reason — that branch was unreachable (BUG-032)');
// 卡死仍优先于一切资源证据：它是独立判据，不由趋势覆盖。
assert.equal(healthReason({ is_hung: true, memory_growth: growthEvidence }).label, '疑似卡死');
assert.equal(healthReason({ health: { issues: ['CPU 负荷较高 (65.0%)'] } }).label, 'CPU 偏高');
assert.equal(agentNextStep({ level: 'idle', memory_growth: growthEvidence }, exact).kind, '内存增长');
assert.equal(agentNextStep({level:'idle',health:{issues:['CPU 负荷较高 (65.0%)']}},exact).detail,'CPU 负荷较高 (65.0%)');
assert.equal(agentNextStep({level:'completed'},null).action,null,'no fake jump affordance without a destination');
console.log('PASS: confirmation, completion, resource reasons and exact/tool-only destinations stay distinct');

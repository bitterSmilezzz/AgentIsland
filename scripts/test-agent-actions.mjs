import assert from 'node:assert/strict';
import { agentNextStep, healthReason } from '../app/ui/js/agent-actions.js';
const exact={exactSession:true,hint:'对应会话'};
assert.deepEqual(agentNextStep({level:'attention',current_action:'批准执行测试'},exact),{kind:'待确认',detail:'批准执行测试',action:'去确认',hint:'对应会话'});
assert.equal(agentNextStep({level:'completed'},exact).action,'查看结果');
assert.equal(agentNextStep({level:'attention'},{exactSession:false,hint:'只打开应用'}).action,'打开工具');
assert.equal(agentNextStep({level:'idle',health:{grade:'partial',issues:[]}},exact),null,'missing observation is not an actionable fault');
assert.equal(healthReason({health:{issues:['CPU 负荷较高 (65.0%)']}}).label,'CPU 偏高');
// BUG-032：Go 侧 EvaluateHealth 收到 memoryText 后直接丢弃（_ = memoryText），
// 只可能产出 CPU 与卡死两类 issues。这条分支目前没有任何真实输入能触发，
// 所以这里不断言它「已支持」，只钉住「措辞对上时前端能分流」这层纯字符串行为，
// 并显式标注真实链路缺失；等 BUG-032 修好、Go 侧开始产出该证据时，
// 应改为用真实 EvaluateHealth 输出驱动，而不是删掉这条注释。
assert.equal(healthReason({health:{issues:['内存连续增长：10 分钟增加 1G']}}).label,'内存增长');
assert.equal(
  healthReason({health:{issues:['CPU 负荷较高 (65.0%)','疑似线程死锁或主循环卡死（长时间高负荷无响应）']}}).label,
  'CPU 偏高',
  'CPU 分支必须先于卡死兜底判定命中，否则会把 resource 提醒错说成卡死');

assert.equal(healthReason({is_hung:true,health:{issues:['CPU 高负荷']}}).label,'疑似卡死');
assert.equal(agentNextStep({level:'idle',health:{issues:['CPU 负荷较高 (65.0%)']}},exact).detail,'CPU 负荷较高 (65.0%)');
assert.equal(agentNextStep({level:'completed'},null).action,null,'no fake jump affordance without a destination');
console.log('PASS: confirmation, completion, resource reasons and exact/tool-only destinations stay distinct');

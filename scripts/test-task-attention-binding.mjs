import assert from 'node:assert/strict';

// SUP-03 的「提醒绑定事件版本」：可点击的提醒必须与它渲染时的那次事件绑定。
// 界面上那个按钮带着任务、运行与文档 revision 三个身份，点击前逐个核对；
// 不符就报「事项已更新，请重新点击」，而不是拿旧按钮去操作新事项。
// 这段判据此前零断言——taskAttentionHtml 的 revision 属性有测试，
// 但没有任何用例点过按钮。

const noop = () => {};
const mkNode = () => ({
  style: {}, dataset: {}, innerHTML: '', textContent: '', hidden: true, disabled: false, title: '',
  classList: { contains: () => false, add: noop, remove: noop, toggle: noop },
  setAttribute: noop, removeAttribute: noop, addEventListener: noop, remove: noop, focus: noop,
});

let summaryValue = null;
const calls = [];
globalThis.window = {
  innerWidth: 1120, innerHeight: 760, devicePixelRatio: 1,
  __TAURI__: {
    core: {
      invoke: async (command, args) => {
        if (command === 'tasks_attention_summary') return summaryValue;
        calls.push({ command, args });
        if (command === 'task_open_source') return { hint: '打开对应会话' };
        return null;
      },
    },
    event: { listen: async () => noop },
  },
};
globalThis.document = {
  documentElement: mkNode(), body: mkNode(),
  querySelector: () => null, querySelectorAll: () => [], addEventListener: noop,
  createElement: mkNode, createTextNode: mkNode, getElementById: () => null,
};
globalThis.addEventListener = noop;
globalThis.removeEventListener = noop;
globalThis.innerWidth = 1120;
globalThis.innerHeight = 760;
globalThis.localStorage = { getItem: () => null, setItem: noop, removeItem: noop };
globalThis.matchMedia = () => ({ matches: false, addEventListener: noop, removeEventListener: noop });
globalThis.requestAnimationFrame = f => setTimeout(f, 0);
globalThis.cancelAnimationFrame = clearTimeout;
globalThis.getComputedStyle = () => ({});

const attention = await import('../app/ui/js/task-attention.js');

const item = {
  task_id: '019c6e27-e55b-73d1-87d8-4e01f1f75043', run_id: '019c6e27-e55b-73d1-87d8-4e01f1f75044',
  title: '整理方案', label: '待回答', agent_id: 'codex',
  target: { exactSession: true, url: 'codex://threads/x', hint: '打开对应会话', label: '打开会话' },
  failure: false, observed: true,
};

// 一个最小的按钮夹具：只有 bindTaskAttention 真正会碰到的那几样能力。
function makeButton(container, attrs) {
  const button = mkNode();
  for (const [key, value] of Object.entries(attrs)) {
    if (key === 'dataset') button.dataset = { ...value };
    else if (key === 'hasAttribute') button.hasAttribute = value;
    else button[key] = value;
  }
  button.closest = () => container;
  return button;
}

function makeContainer(dataset) {
  const feedback = mkNode();
  return {
    dataset,
    querySelector: selector => (selector === '[role=status]' ? feedback : null),
    feedback,
  };
}

// 1) 版本对得上：点击确实发起命令，并带上渲染时那次事件的 revision。
summaryValue = { revision: 7, total: 1, human_count: 1, failed_count: 0, first: item };
await attention.refreshTaskAttention();
assert.equal(attention.getTaskAttention().revision, 7, 'the summary must be readable before binding');

const goodContainer = makeContainer({ attentionTask: item.task_id, attentionRun: item.run_id, attentionRevision: '7' });
const sourceButton = makeButton(goodContainer, { dataset: {}, hasAttribute: name => name === 'data-task-summary-source' });
calls.length = 0;
attention.bindTaskAttention({ querySelectorAll: selector => selector.includes('data-task-summary-source') ? [sourceButton] : [] });
await sourceButton.onclick({ stopPropagation: noop });
assert.deepEqual(calls.map(call => call.command), ['task_open_source'], 'a fresh reminder opens the source exactly once');
assert.equal(calls[0].args.id, item.task_id, 'the command must name the reminder task');
assert.equal(calls[0].args.expectedRevision, 7, 'the command must carry the revision the reminder was rendered from');
assert.equal(goodContainer.feedback.hidden, true, 'a success clears the feedback line');

// 2) 同一次提醒，但文档已推进到新 revision：旧按钮不得操作新事项。
const staleContainer = makeContainer({ attentionTask: item.task_id, attentionRun: item.run_id, attentionRevision: '6' });
const staleButton = makeButton(staleContainer, { dataset: {}, hasAttribute: name => name === 'data-task-summary-source' });
calls.length = 0;
attention.bindTaskAttention({ querySelectorAll: () => [staleButton] });
await staleButton.onclick({ stopPropagation: noop });
assert.deepEqual(calls, [], 'a stale reminder must not issue any command');
assert.equal(staleContainer.feedback.hidden, false, 'a stale reminder must say so instead of doing nothing');
assert.match(staleContainer.feedback.textContent, /事项已更新，请重新点击/, 'the sentence is the one the user is told');

// 3) 任务或运行换了：同样是旧按钮，同样不得发命令。这是「提醒绑定事件版本」里
//    比 revision 更细的一层，两个 id 各自都要挡住。
for (const [label, dataset] of [
  ['another task', { attentionTask: 'somebody-else', attentionRun: item.run_id, attentionRevision: '7' }],
  ['another run', { attentionTask: item.task_id, attentionRun: 'somebody-else', attentionRevision: '7' }],
]) {
  const container = makeContainer(dataset);
  const button = makeButton(container, { dataset: {}, hasAttribute: name => name === 'data-task-summary-source' });
  calls.length = 0;
  attention.bindTaskAttention({ querySelectorAll: () => [button] });
  await button.onclick({ stopPropagation: noop });
  assert.deepEqual(calls, [], label + ': a reminder from a different event must not issue a command');
  assert.match(container.feedback.textContent, /事项已更新/, label + ': it must say the item changed');
}

// 4) 概览按钮（data-task-summary-list）不看单个事项，只带 revision：
//    它仍然必须把当时的 revision 交出去，否则后端无法拒绝过期请求。
const generalContainer = makeContainer({});
const generalButton = makeButton(generalContainer, { dataset: {}, hasAttribute: name => name === 'data-task-summary-list' });
calls.length = 0;
attention.bindTaskAttention({ querySelectorAll: () => [generalButton] });
await generalButton.onclick({ stopPropagation: noop });
assert.deepEqual(calls.map(call => call.command), ['task_show_workbench'], 'the overview button opens the workbench');
assert.equal(calls[0].args.id, null, 'the overview button names no task');
assert.equal(calls[0].args.expectedRevision, null, 'the overview button sends no revision guard');

// 5) 调用失败时，错误要落到反馈行，且按钮要恢复可点——不然用户只能刷新页面。
globalThis.window.__TAURI__.core.invoke = async (command, args) => {
  if (command === 'tasks_attention_summary') return summaryValue;
  throw new Error('后端拒绝');
};
const failContainer = makeContainer({ attentionTask: item.task_id, attentionRun: item.run_id, attentionRevision: '7' });
const failButton = makeButton(failContainer, { dataset: {}, hasAttribute: name => name === 'data-task-summary-source' });
attention.bindTaskAttention({ querySelectorAll: () => [failButton] });
await failButton.onclick({ stopPropagation: noop });
assert.equal(failContainer.feedback.hidden, false, 'a refusal must be visible');
assert.equal(failContainer.feedback.textContent, '后端拒绝', 'the refusal sentence is shown as given');
assert.equal(failButton.disabled, false, 'the button must come back so the user can retry');

console.log('PASS: a reminder is bound to the event it was rendered from');

import {invoke} from './tauri.js';
import {pageRequest} from './page-host.js';

// 定时任务页。读取走 schedule_snapshot，写入走 schedule_add / schedule_remove /
// schedule_set_paused。四条命令都**不接受前端传路径**——路径由 Rust 侧解析，
// 所以这一页没有任何「打开某个文件」的入口，也就不存在让界面读到别处去的可能。
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({'&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'}[c]));

const WEEKDAYS = {1: '一', 2: '二', 3: '三', 4: '四', 5: '五', 6: '六', 7: '日'};
const pad = value => String(value).padStart(2, '0');

function formatTime(ms) {
  if (!Number.isFinite(ms)) return '时间未知';
  const date = new Date(ms);
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

const SPEC_LABELS = [
  [/^Once \{ target_ms: (-?\d+) \}$/, m => `一次 · ${formatTime(Number(m[1]))}`],
  [/^Hourly \{ minute: (\d+) \}$/, m => `每小时第 ${m[1]} 分`],
  [/^Daily \{ hour: (\d+), minute: (\d+) \}$/, m => `每天 ${pad(m[1])}:${pad(m[2])}`],
  [/^Weekly \{ weekday: (\d+), hour: (\d+), minute: (\d+) \}$/, m => `每周${WEEKDAYS[Number(m[1])] ?? '?'} ${pad(m[2])}:${pad(m[3])}`],
];

// 规格字符串来自 Rust 的 Debug 输出。认不出的形态**原样显示**而不是猜一个——
// 猜错的排期说明比不显示更误导人。
export function specLabel(spec) {
  for (const [pattern, render] of SPEC_LABELS) {
    const match = pattern.exec(spec ?? '');
    if (match) return render(match);
  }
  return String(spec ?? '未知排期');
}

const STATE_LABELS = {
  Active: '启用', Paused: '已暂停', BudgetExhausted: '额度用尽', Cancelled: '已取消', Finished: '排期已结束',
};

export function schedulesRowsHtml(snapshot) {
  const tasks = Array.isArray(snapshot?.tasks) ? snapshot.tasks : [];
  if (!tasks.length) {
    return '<p class="wb-empty">还没有定时任务。用下面的表单建一条。</p>';
  }
  return tasks.map(task => `<article class="connection-row" data-schedule-row="${esc(task.id)}">
    <div><strong>${esc(specLabel(task.spec))}</strong>
    <p>${esc(task.id)} · ${esc(STATE_LABELS[task.state] ?? task.state)}
    · 已触发 ${Number(task.fire_count) || 0} 次 · 错过 ${Number(task.missed_count) || 0} 次</p></div>
    <div class="workspace-row-actions">
      <span class="mini-btn" aria-disabled="true">下次 ${task.next_occurrence_ms == null ? '无' : esc(formatTime(task.next_occurrence_ms))}</span>
      <button type="button" class="mini-btn" data-schedule-pause="${esc(task.id)}" data-schedule-paused="${task.state === 'Paused' ? 'true' : 'false'}">${task.state === 'Paused' ? '恢复' : '暂停'}</button>
      <button type="button" class="mini-btn" data-schedule-remove="${esc(task.id)}">删除</button>
    </div>
  </article>`).join('');
}
// 一次性任务的时间由用户选。界面**不替用户猜**——以前这里写死「一分钟后」，
// 用户既看不到这个默认值，也没法改。
export function parseLocalDateTime(value) {
  const match = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/.exec(String(value ?? '').trim());
  if (!match) return null;
  const [year, month, day, hour, minute] = match.slice(1).map(Number);
  const at = new Date(year, month - 1, day, hour, minute, 0, 0);
  // 拒绝 2026-02-31 这类会被 Date 顺延的日期：顺延出来的时刻不是用户选的。
  if (at.getFullYear() !== year || at.getMonth() !== month - 1 || at.getDate() !== day
      || at.getHours() !== hour || at.getMinutes() !== minute) return null;
  return at.getTime();
}

// 表单默认值：下一个整五分钟再加十分钟，给用户一个可改的起点。
export function defaultOnceAt(now = Date.now()) {
  const at = new Date(now + 10 * 60_000);
  at.setSeconds(0, 0);
  at.setMinutes(at.getMinutes() + ((5 - (at.getMinutes() % 5)) % 5));
  const pad2 = value => String(value).padStart(2, '0');
  return `${at.getFullYear()}-${pad2(at.getMonth() + 1)}-${pad2(at.getDate())}T${pad2(at.getHours())}:${pad2(at.getMinutes())}`;
}

// 表单 → 命令参数。kind 决定哪些字段有意义，其余**一律不传**，
// 免得把界面上残留的数字当成用户意图。
export function requestFromForm(values, now = Date.now()) {
  const kind = values.kind;
  const spec = {kind};
  if (kind === 'hourly') spec.minute = Number(values.minute);
  if (kind === 'daily') { spec.hour = Number(values.hour); spec.minute = Number(values.minute); }
  if (kind === 'weekly') { spec.weekday = Number(values.weekday); spec.hour = Number(values.hour); spec.minute = Number(values.minute); }
  if (kind === 'once') {
    const target = parseLocalDateTime(values.once_at);
    if (target === null) throw new RangeError('一次性任务需要选择执行时间（本地时间）');
    if (target <= now) throw new RangeError('一次性任务的时间必须晚于现在');
    spec.target_ms = target;
  }
  return {id: values.id, spec, overlap: values.overlap};
}

export function pageSchedules(now = Date.now()) {
  return `<form class="wb-form" data-schedule-form>
    <div class="wb-form-row">
      <label>任务 id<input name="id" required pattern="[A-Za-z0-9._-]+" placeholder="nightly"></label>
      <label>排期<select name="kind">
        <option value="daily">每天</option><option value="hourly">每小时</option>
        <option value="weekly">每周</option><option value="once">一次</option>
      </select></label>
      <label>小时<input name="hour" type="number" min="0" max="23" value="9"></label>
      <label>分钟<input name="minute" type="number" min="0" max="59" value="0"></label>
      <label>星期<input name="weekday" type="number" min="1" max="7" value="1"></label>
      <label>一次性时间<input name="once_at" type="datetime-local" value="${defaultOnceAt(now)}"></label>
    </div>
    <div class="wb-form-row">
      <label>重叠策略<select name="overlap">
        <option value="skip">跳过</option><option value="queue">排队</option><option value="replace">替换</option>
      </select></label>
      <button type="submit" class="mini-btn">新建任务</button>
      <span class="wb-form-status" data-schedule-status role="status"></span>
    </div>
  </form>
  <div data-schedules-root><p class="wb-empty">正在读取定时任务…</p></div>`;
}

export async function hydrateSchedules(root) {
  if (!root) return;
  const owns = pageRequest(root);
  let snapshot;
  try {
    snapshot = await invoke('schedule_snapshot');
  } catch (error) {
    if (!owns()) return;
    // 读不懂就说读不懂：这里**不**退化成空列表。空列表会让人以为「没配过任务」，
    // 而实际是文件坏了——两者的处理方式完全不同。
    root.innerHTML = `<p class="wb-empty" role="alert">定时任务读不出来：${esc(error?.message ?? error)}</p>`;
    root.dataset.pageReady = 'true';
    return;
  }
  if (!owns()) return;
  root.innerHTML = schedulesRowsHtml(snapshot);
  root.dataset.pageReady = 'true';
  bindActions(root);
}

function bindActions(root) {
  const host = root.parentElement;
  const status = host?.querySelector('[data-schedule-status]');
  const report = (message, ok) => {
    if (!status) return;
    status.textContent = message;
    status.dataset.tone = ok ? 'ok' : 'error';
  };
  const refresh = () => hydrateSchedules(root);
  const form = host?.querySelector('[data-schedule-form]');
  if (form && form.dataset.bound !== 'true') {
    form.dataset.bound = 'true';
    form.addEventListener('submit', async event => {
      event.preventDefault();
      const values = Object.fromEntries(new FormData(form).entries());
      try {
        await invoke('schedule_add', requestFromForm(values));
        report('已新建。', true);
        form.reset();
        await refresh();
      } catch (error) {
        // 把 Rust 的原话显示出来：界面自己编一句「保存失败」，
        // 会让人不知道到底是 id 还是排期不合法。
        report(String(error?.message ?? error), false);
      }
    });
  }
  root.querySelectorAll('[data-schedule-pause]').forEach(button => {
    button.addEventListener('click', async () => {
      const paused = button.dataset.schedulePaused === 'true';
      try {
        await invoke('schedule_set_paused', {id: button.dataset.schedulePause, paused: !paused});
        await refresh();
      } catch (error) {
        report(String(error?.message ?? error), false);
      }
    });
  });
  root.querySelectorAll('[data-schedule-remove]').forEach(button => {
    button.addEventListener('click', async () => {
      try {
        await invoke('schedule_remove', {id: button.dataset.scheduleRemove});
        await refresh();
      } catch (error) {
        report(String(error?.message ?? error), false);
      }
    });
  });
}

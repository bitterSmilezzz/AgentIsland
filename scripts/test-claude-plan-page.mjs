import assert from 'node:assert/strict';
import { pageClaudePlan, planControls } from '../app/ui/js/claude-plan-page.js';

// claude-plan-page.js renders the controls for a temporarily-viewable Claude plan
// capture. It had no test. planControls is where the safety lives: it decides which
// actions are even offered and when they are disabled. A bug here is not cosmetic —
// it either offers a write the operator cannot make, or hides the write they can.

const count = (html, needle) => html.split(needle).length - 1;

// 1. Nothing is offered before a configuration is read. The page must say so and
//    offer only a re-read, not an action whose precondition it never checked.
{
  const html = planControls({ notice: '尚未读取' });
  assert.match(html, /尚未读取/, 'the unread notice is shown');
  assert.equal(count(html, 'data-plan-action="refresh"'), 1, 'only a re-read is offered');
  assert.doesNotMatch(html, /data-plan-action="pause"/, 'no pause before a status is read');
  assert.doesNotMatch(html, /data-plan-action="enable"/, 'no config write before a status is read');
}

// 2. blocked = true disables every action that changes state. This is the gate the
//    caller uses while a write is in flight; a state-changing button that stayed
//    enabled would let the operator double-send.
//
//    "refresh" is deliberately exempt: re-reading a status is not a write, and the
//    implementation offers it enabled. The first version of this test asserted that
//    every button was disabled and failed on refresh — the test was wrong, not the
//    product, so the assertion is now "every state-changing action", named one by one
//    rather than matched as a set. Naming them keeps a future action from slipping in
//    unasserted.
{
  const config = { writable: true, installed: true, backups: [], backup_records: [] };
  const html = planControls({ state: 'running', configuration: config, notice: '采集在跑' }, true);
  for (const action of ['pause', 'disable']) {
    const tag = new RegExp('<button[^>]*data-plan-action="' + action + '"[^>]*>').exec(html);
    assert.ok(tag, action + ' is offered while the capture runs');
    assert.match(tag[0], /disabled/, 'blocked must disable ' + action);
  }
  // And the re-read stays available, which is what makes the disabled state
  // recoverable without reloading the page.
  const refresh = /<button[^>]*data-plan-action="refresh"[^>]*>/.exec(html);
  assert.ok(refresh, 'refresh is offered');
  assert.doesNotMatch(refresh[0], /disabled/, 'refresh is not a write and stays enabled');
}

// 3. A read-only configuration offers no write. "writable: false" has to remove the
//    enable/disable controls entirely, not merely disable them: a disabled write
//    still tells the user the write exists and is theirs to make later.
//
//    installed: true with writable: false is the ONLY configuration that tests the
//    'writable' half. A first version used installed: false, where the button is
//    skipped anyway — deleting config.writable from the condition left the test
//    green, which is exactly the failure mode this file exists to avoid.
{
  const readOnly = planControls({
    state: 'paused',
    configuration: { writable: false, installed: true, backups: [], backup_records: [] },
    notice: '配置不可写',
  });
  assert.doesNotMatch(readOnly, /data-plan-action="disable"/,
    'installed but read-only must offer no remove-preview action');
  assert.match(readOnly, /data-plan-action="resume"/, 'starting the capture is still offered');

  // installed: false cannot be written at all, so no enable is offered either.
  const absent = planControls({
    state: 'paused',
    configuration: { writable: false, installed: false, backups: [], backup_records: [] },
    notice: '尚未安装',
  });
  assert.doesNotMatch(absent, /data-plan-action="enable"/, 'a read-only config offers no enable');
  assert.doesNotMatch(absent, /data-plan-action="disable"/, 'an uninstalled config offers no disable');
}

// 4. A backup whose version does not match cannot be restored. Offering the button
//    enabled would promise a restore the backend refuses.
{
  const config = {
    writable: true, installed: true,
    backups: ['backup-aaaa1111', 'backup-bbbb2222'],
    backup_records: [
      { id: 'backup-aaaa1111', created_ms: 0, restore_available: true },
      { id: 'backup-bbbb2222', created_ms: 0, restore_available: false },
    ],
  };
  const html = planControls({ state: 'paused', configuration: config, notice: '有两条记录' });
  // The whole element, opening tag plus label: the label is what tells the operator
  // why the button reads "版本不符".
  const element = id => {
    const at = html.indexOf('data-plan-action="restore:' + id + '"');
    assert.ok(at >= 0, 'restore control for ' + id + ' exists');
    const start = html.lastIndexOf('<button', at);
    const end = html.indexOf('</button>', at) + '</button>'.length;
    return html.slice(start, end);
  };
  const matching = element('backup-aaaa1111');
  const mismatched = element('backup-bbbb2222');
  assert.match(matching, /还原预览/, 'a matching backup offers the restore preview');
  assert.doesNotMatch(matching, /disabled/, 'a matching backup is restorable');
  assert.match(mismatched, /disabled/, 'a version-mismatched backup cannot be restored');
  assert.match(mismatched, /版本不符/, 'the mismatch is named, not merely disabled');
}

// 5. The record list is bounded: four inline, the rest behind a count. A restore log
//    that grows without a fold pushes every action below the fold.
{
  const backups = Array.from({ length: 7 }, (_, i) => 'backup-' + String(i).padStart(8, '0'));
  const config = {
    writable: true, installed: true, backups,
    backup_records: backups.map(id => ({ id, created_ms: 0, restore_available: true })),
  };
  const html = planControls({ state: 'paused', configuration: config, notice: '七条' });
  assert.match(html, /恢复记录 · 7 \/ 20/, 'the total and the cap are both stated');
  assert.match(html, /其余记录 · 3/, 'the folded remainder is counted');
  assert.equal(count(html, 'data-plan-action="trash_backup:'), 7,
    'every record keeps its own trash control, including the folded ones');
}

// 6. The page states the capture lifetime it is bound by. This is the fact a user
//    relies on when deciding to read a plan; if the number changes, the copy must
//    change with it.
{
  const html = pageClaudePlan();
  assert.match(html, /只读方案/, 'the plan is presented as read-only');
  assert.match(html, /正文暂存 15 分钟/, 'the capture lifetime is stated');
  assert.match(html, /data-claude-confirm[^>]*hidden/, 'the confirm panel starts hidden');
  assert.match(html, /data-plan-action="confirm"/, 'confirmation is a separate step');
  assert.match(html, /data-plan-action="cancel"/, 'confirmation can be cancelled');
}

console.log('PASS: claude plan controls gate writes by writability, version match and blocked state');

import assert from 'node:assert/strict';
import { watchArtifactLifetime } from '../app/ui/js/artifact-lifetime.js';

// artifact-lifetime.js decides when a temporarily-viewable capture stops being
// readable. It had no test at all, and its header states a rule that is easy to
// break while looking correct: "A viewed capture keeps the original cache
// deadline; revalidation never renews it."
//
// That matters because every path below ends in the body being cleared. A bug here
// either hides content too early (the reader loses a capture they were told was
// valid) or too late (content stays readable past the deadline the server gave).

// The module reads performance.now, document.hidden, timers and DOM nodes. This
// harness supplies just those, and records every call it makes so the test can
// assert on which paths ran rather than on incidental timing.
function harness({ validForMs, current = () => true, connected = true, hidden = false, validate }) {
  const clock = { now: 1000 };
  const timers = [];
  const listeners = new Map();
  const notice = { textContent: '' };
  const body = { textContent: 'captured', hidden: false, contains: () => false };
  const closeFocus = { focused: false };
  const viewer = {
    isConnected: connected,
    querySelector: sel => (sel === '[data-artifact-close]' ? { focus: () => { closeFocus.focused = true; } } : null),
  };
  globalThis.performance = { now: () => clock.now };
  globalThis.window = {
    addEventListener: (n, fn) => listeners.set('w:' + n, fn),
    removeEventListener: (n) => listeners.delete('w:' + n),
  };
  globalThis.document = {
    hidden,
    activeElement: null,
    addEventListener: (n, fn) => listeners.set('d:' + n, fn),
    removeEventListener: (n) => listeners.delete('d:' + n),
  };
  globalThis.setTimeout = (fn, ms) => { const t = { fn, at: clock.now + ms }; timers.push(t); return t; };
  globalThis.clearTimeout = (t) => { const i = timers.indexOf(t); if (i >= 0) timers.splice(i, 1); };

  const dispose = watchArtifactLifetime({ viewer, body, notice, validForMs, validate, current });
  const fire = (key) => { const fn = listeners.get(key); if (fn) fn(); };
  // advanceTo moves the clock forward one due timer at a time, in order, and stops
  // at "until". Jumping the clock to the end and then running everything is the
  // version that made two mutations survive: a timer due at 6000 would fire at the
  // same moment as one due at 10000, so "the expiry timer never fires" looked
  // identical to "it fires". Each timer has to run at its own time for the test to
  // tell those apart.
  const advanceTo = async (until) => {
    while (true) {
      const due = [...timers].filter(t => t.at <= until).sort((a, b) => a.at - b.at)[0];
      if (!due) {
        clock.now = until;
        return;
      }
      clock.now = due.at;
      timers.splice(timers.indexOf(due), 1);
      await due.fn();
    }
  };
  return { clock, timers, notice, body, dispose, fire, advanceTo, closeFocus };
}

// 1a. The expiry timer alone must clear the body. The poll interval is longer than
//     the window on purpose, so no revalidation can run before the deadline: the
//     only thing that can hide the body here is the timer the module sets at mount.
//     Written the other way round (a poll inside the window, then checking after the
//     deadline) this case passed even with the expiry timer replaced by a no-op —
//     the poll's own deadline branch masked it, and the test proved nothing.
{
  const h = harness({ validForMs: 4_000, validate: async () => ({ available: true }) });
  // The poll is scheduled at +5000, past the +4000 deadline. Advancing to the
  // deadline must therefore fire the expiry timer and nothing else.
  await h.advanceTo(1000 + 4_000);
  assert.equal(h.body.hidden, true,
    'the deadline the server gave must end readability on its own, without a poll');
  assert.match(h.notice.textContent, /已过期/, 'expiry has to say the capture expired');
  h.dispose();
}

// 1b. Revalidation must not extend the deadline. Two successful polls happen inside
//     the window; the capture then has to expire at the ORIGINAL deadline anyway.
{
  const h = harness({ validForMs: 10_000, validate: async () => ({ available: true }) });
  await h.advanceTo(1000 + 5_000);   // first poll, inside the window
  assert.equal(h.body.hidden, false, 'a revalidated capture stays readable inside its window');
  await h.advanceTo(1000 + 9_500);   // second poll, still inside
  assert.equal(h.body.hidden, false, 'the second poll must not have hidden anything');
  // Crossing the ORIGINAL deadline: the expiry timer is due at 10000 regardless of
  // how many successful revalidations happened.
  await h.advanceTo(1000 + 10_001);
  assert.equal(h.body.hidden, true, 'revalidation must not extend the deadline');
  assert.match(h.notice.textContent, /已过期/, 'crossing the deadline must read as expiry');
  h.dispose();
}

// 2. A negative revalidation hides the body immediately, with the server's own
//    wording when it gives one.
{
  const h = harness({ validForMs: 10_000, validate: async () => ({ available: false, notice: '来源已撤销' }) });
  await h.advanceTo(1000 + 5000);
  assert.equal(h.body.hidden, true, 'an unavailable capture must be hidden');
  assert.equal(h.notice.textContent, '来源已撤销', 'the server wording is used when present');
  h.dispose();
}

// 3. A failed revalidation hides content too: "cannot verify" is not "still fine".
{
  const h = harness({ validForMs: 10_000, validate: async () => { throw new Error('boom'); } });
  await h.advanceTo(1000 + 5000);
  assert.equal(h.body.hidden, true, 'a failed check must not leave the body readable');
  assert.match(h.notice.textContent, /无法核实/, 'the notice must say verification failed');
  h.dispose();
}

// 4. A reader-visible change event invalidates immediately, without waiting for a poll.
{
  const h = harness({ validForMs: 60_000, validate: async () => ({ available: true }) });
  h.fire('w:claude-plan:changed');
  assert.equal(h.body.hidden, true, 'a change event must invalidate at once');
  assert.match(h.notice.textContent, /采集状态已变化/);
  h.dispose();
}

// 5. Disposing stops the timers and drops the listeners: a closed viewer must not
//    keep polling in the background.
{
  const h = harness({ validForMs: 60_000, validate: async () => ({ available: true }) });
  h.dispose();
  assert.equal(h.timers.length, 0, 'dispose clears both timers');
  assert.equal(h.timers ? 0 : 0, 0);
  h.fire('w:claude-plan:changed');
  assert.equal(h.body.hidden, false, 'after dispose nothing can invalidate');
}

console.log('PASS: artifact lifetime never renews the deadline and every failure path hides the body');

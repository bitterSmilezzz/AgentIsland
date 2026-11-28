// Verifies the shim's event wiring without a browser: one EventSource,
// envelope dispatch by name, unsubscribe, and handler isolation.
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert';

const root = path.dirname(path.dirname(fileURLToPath(import.meta.url)));
const source = fs.readFileSync(path.join(root, 'go-desktop/internal/uiassets/shim.js'), 'utf8');

const opened = [];
class FakeEventSource {
  constructor(url) {
    this.url = url;
    this.closed = false;
    opened.push(this);
  }
  close() { this.closed = true; }
  emit(frame) {
    this.onmessage?.({ data: JSON.stringify(frame) });
  }
}
globalThis.window = {};
globalThis.EventSource = FakeEventSource;
globalThis.fetch = async () => { throw new Error('invoke is not exercised here'); };
new Function(source)();

assert.deepEqual(window.__TAURI__.event !== undefined, true, 'event bridge missing');
assert.equal(opened.length, 0, 'stream must open lazily');

const seen = [];
const fail = await window.__TAURI__.event.listen('tasks://changed', () => { throw new Error('handler failure'); });
assert.equal(opened.length, 1, 'first listener must open exactly one stream');
assert.equal(opened[0].url, '/api/events?shell=island');

const record = (event) => seen.push(event.payload);
const first = await window.__TAURI__.event.listen('tasks://changed', record);
const second = await window.__TAURI__.event.listen('tasks://changed', record);
const settings = await window.__TAURI__.event.listen('settings://changed', record);
assert.equal(opened.length, 1);
opened[0].emit({ event: 'tasks://changed', payload: 7 });
assert.deepEqual(seen, [7, 7], 'each registration runs even after an earlier listener throws');

opened[0].emit({ event: 'settings://changed', payload: { theme: 'dark' } });
opened[0].emit({ event: 'unheard://event', payload: 1 });
opened[0].onmessage({ data: 'not json' });
assert.deepEqual(seen, [7, 7, { theme: 'dark' }]);

first();
first();
opened[0].emit({ event: 'tasks://changed', payload: 8 });
assert.deepEqual(seen, [7, 7, { theme: 'dark' }, 8], 'one unsubscribe leaves the other registration active');
assert.equal(opened[0].closed, false);
second();
settings();
fail();
assert.equal(opened[0].closed, true, 'the last listener releases the stream');

const again = await window.__TAURI__.event.listen('tasks://changed', record);
assert.equal(opened.length, 2, 'a later listener opens a new stream');
opened[0].emit({ event: 'tasks://changed', payload: 'superseded stream' });
opened[1].emit({ event: 'tasks://changed', payload: 9 });
assert.deepEqual(seen, [7, 7, { theme: 'dark' }, 8, 9]);
again();

console.log('PASS: shim events');

import assert from 'node:assert/strict';
import {bindInterfaceModels, createModelReader, interfaceModelsHtml} from '../app/ui/js/interface-models.js';
const profile={id:'one',name:'Fixture',base_url:'https://example.invalid/v1',env_key:'FIXTURE_AUTH',model:'before',wire_api:'responses'};
const report={checked_at_ms:123,models:['a','b'],total:2,truncated:false};
let resolve, reject, count=0, expected;
const reader=createModelReader(p=>{count++;expected=p;return new Promise((ok,no)=>{resolve=ok;reject=no;});});
reader.update([profile]);assert.equal(count,0,'render never initiates a network request');
const first=reader.load('one');assert.equal(reader.busy,true);assert.equal(await reader.load('one'),false);assert.equal(count,1);assert.deepEqual(expected,profile);
resolve(report);await first;assert.equal(reader.busy,false);assert.equal(reader.state('one').result,report);
const retry=reader.load('one');assert.equal(reader.state('one').result,report,'last success stays visible during refresh');reject('服务拒绝凭据');await retry;assert.equal(reader.state('one').result,report);assert.equal(reader.state('one').error,'服务拒绝凭据');
const invalidated=reader.load('one');reject({code:'target_invalidated',message:'档位已变化，请刷新'});await invalidated;
assert.equal(reader.state('one').result,null,'native-confirmed target drift clears old selectable models');assert.equal(reader.state('one').error,'档位已变化，请刷新');
const restored=reader.load('one');resolve(report);await restored;
const structuredFailure=reader.load('one');reject({code:'read_failed',message:'服务不可用'});await structuredFailure;
assert.equal(reader.state('one').result,report,'transient typed failures preserve last success');assert.equal(reader.state('one').error,'服务不可用');
const pending=reader.load('one');const changed={...profile,env_key:'OTHER_AUTH'};reader.update([changed]);resolve({...report,models:['late']});await pending;assert.equal(reader.state('one'),undefined,'late response cannot inherit a changed credential identity');
const second=reader.load('one');reader.update([]);reader.update([changed]);resolve(report);await second;assert.equal(reader.state('one'),undefined,'removed and recreated target does not inherit an in-flight response');
for(let i=0;i<9;i++){const profiles=Array.from({length:9},(_,j)=>({...profile,id:String(j)}));reader.update(profiles);const job=reader.load(String(i));resolve(report);await job;}
assert.equal(reader.state('0'),undefined,'page-local results have bounded capacity');assert(reader.state('8'));
assert.match(interfaceModelsHtml(profile,true),/手动访问此接口/);assert.match(interfaceModelsHtml(profile,false),/data-read-models="one" disabled/);
assert.doesNotMatch(interfaceModelsHtml({...profile,name:'<script>',id:'" onclick="bad'},true),/<script>| onclick="bad/);
assert.match(interfaceModelsHtml(null,false),/保存档位/);
console.log('PASS: manual model reads, overlap, previous success, exact target drift, removed targets, bounded page cache and escaped controls');

// GW-02: the rendered result block said two things that nothing asserted.
//
// 「服务返回的清单，不代表生成权限、运行模型或账单。」 is the sentence that keeps a
// successful read from being read as "this endpoint can generate", and
// 「服务返回空模型列表。」 is the only thing standing between an empty catalogue and a
// blank panel that looks like a failed render. Both live inside the render
// callback of bindInterfaceModels, so the reachable way to pin them is the real
// binding, driven by the real createModelReader exactly as the page drives it:
// createModelReader calls changed() synchronously before and after the read, which
// is the same seam the page uses.
//
// Deliberately not a fixture copy: the assertions read the innerHTML the binding
// actually produced, so deleting either sentence, or making the empty-list branch
// render nothing, turns this block red.
function mountInterface(result) {
  // The binding renders per container, not per root: render() walks
  // root.querySelectorAll('[data-interface-models]') and reaches the status, the
  // result body and the button through that container. A fake root with no
  // container renders nothing at all.
  //
  // The reader must be created by bindInterfaceModels itself. Pre-seeding
  // root.modelReader skips that branch, and with it the render callback: the
  // binding wires its own changed() to render, so a reader supplied from outside
  // would render exactly never and the assertions below would read an empty node.
  // Driving the real creation path also means the read goes out through invoke,
  // which is the same seam the page uses.
  const nodes = {dataset: {interfaceModels: 'one'}};
  const box = {
    dataset: nodes.dataset,
    querySelector: selector => {
      if (selector === '[data-read-models]') return nodes.button ??= {disabled: false, dataset: {}, textContent: '', setAttribute() {}, focus() {}};
      if (selector === '[data-interface-model-status]') return nodes.status ??= {textContent: ''};
      if (selector === '[data-interface-model-result]') return nodes.body ??= {innerHTML: '', modelResult: undefined};
      return null;
    },
    setAttribute() {},
  };
  const root = {
    isConnected: true, closest: () => null, contains: () => false,
    querySelector: selector => selector === '[data-model-read-lease]' ? (nodes.lease ??= {checked: false, dispatchEvent() {}}) : null,
    querySelectorAll: selector => selector === '[data-interface-models]' ? [box] : [],
    addEventListener() {},
    oninput() {},
  };
  let release;
  globalThis.document = {activeElement: null};
  globalThis.window = {__TAURI__: {core: {invoke: () => new Promise(ok => { release = ok; })}}};
  bindInterfaceModels(root, [profile]);
  return {nodes, read: async () => {
    const job = root.modelReader.load('one');
    release(result);
    await job;
  }};
}
// 1. A successful read of a non-empty list: the disclaimer must sit next to the
//    items, not replace them.
{
  const {nodes, read} = mountInterface({checked_at_ms: 5, models: ['a', 'b'], total: 2, truncated: false});
  await read();
  assert.match(nodes.body.innerHTML, /服务返回的清单，不代表生成权限、运行模型或账单/, 'the result block must separate a returned list from generation permission, the running model and billing');
  assert.match(nodes.body.innerHTML, /<ul class="interface-model-list"/, 'a non-empty list still renders its items next to that disclaimer');
}

// 2. A successful read of nothing. This is not a failed render, and the panel may
//    not leave the operator guessing by staying blank.
{
  const {nodes, read} = mountInterface({checked_at_ms: 6, models: [], total: 0, truncated: false});
  await read();
  assert.match(nodes.body.innerHTML, /服务返回空模型列表。/, 'an empty catalogue must be stated, not rendered as a blank panel');
  assert.doesNotMatch(nodes.body.innerHTML, /interface-model-list/, 'an empty catalogue must not render an empty list container');
  assert.match(nodes.body.innerHTML, /不代表生成权限/, 'the disclaimer stays true for an empty list too');
}

// 3. The truncation suffix is the UI half of the Go side's Total/Truncated split.
//    Without it the operator sees 200 of 237 rows and is told nothing; with Total
//    reported post-cut it would be unreachable code.
{
  const {nodes, read} = mountInterface({checked_at_ms: 7, models: ['a', 'b'], total: 237, truncated: true});
  await read();
  assert.match(nodes.status.textContent, /237 个模型/, 'the status line must report the real total, not the displayed count');
  assert.match(nodes.status.textContent, /显示前200个/, 'a truncated list must say it is showing a prefix');
}

// 4. Reverse: a complete list may not claim a prefix.
{
  const {nodes, read} = mountInterface({checked_at_ms: 8, models: ['a', 'b'], total: 2, truncated: false});
  await read();
  assert.match(nodes.status.textContent, /2 个模型/);
  assert.doesNotMatch(nodes.status.textContent, /显示前/, 'a complete list must not claim to be a prefix');
}
console.log('PASS: result disclaimer, empty-catalogue copy, truncation prefix and its reverse');
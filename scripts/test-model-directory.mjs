import assert from 'node:assert/strict';
import { configuredModels, modelDirectoryHtml, configuredInterfaces, interfaceDirectoryHtml, bindModelDirectory, bindModelWorkspace } from '../app/ui/js/models-page.js';

const primary = { id: 'one', name: 'Primary', model: 'Model', provider_id: 'Provider', base_url: 'https://example.invalid/v1', wire_api: 'responses' };
const profiles = [primary, { ...primary, id: 'two', name: 'Alternate' }, { ...primary, id: 'three', base_url: 'https://other.invalid/v1' }];
const status = { configured_model: 'Model', configured_provider: 'Provider', current_draft: primary };
const rows = configuredModels(status, profiles);
assert.equal(rows.length, 2, 'same model on different endpoints must remain distinct');
assert.equal(rows[0].current, true);
assert.equal(rows[0].profiles.length, 2, 'profiles sharing a target are grouped');
assert.equal(rows[1].current, false);
assert.equal(configuredModels(status, [...profiles, { ...primary, wire_api: 'chat' }]).length, 3, 'protocols remain distinct');
assert.equal(configuredModels({ ...status, config_error: 'invalid' }, []).length, 0, 'failed config cannot supply a current target');
assert.equal(configuredModels({ ...status, config_error: 'invalid' }, profiles).some(row => row.current), false);
assert.match(modelDirectoryHtml(status, [], false), /目录可能不完整/);
assert.doesNotMatch(modelDirectoryHtml(status, []), /目录可能不完整/);
assert.match(modelDirectoryHtml({}, []), /尚未指定模型/);
const unsafeName = modelDirectoryHtml({}, [{ ...primary, model: '<script>alert(1)</script>' }]);
assert.match(unsafeName, /&lt;script&gt;/);
assert.doesNotMatch(unsafeName, /<script>/);


assert.equal(rows[0].choices.length, 2);
assert.equal(rows[0].choices[0].id, 'one');
assert.match(modelDirectoryHtml({ ...status, revision:'fixture' }, profiles), /data-model-profile="one"/);
assert.match(modelDirectoryHtml({ ...status, revision:'fixture', config_error:'invalid' }, profiles), /data-model-profile="one" disabled/);
assert.match(modelDirectoryHtml({ ...status, revision:'fixture' }, profiles, false), /data-model-profile="one" disabled/);
assert.match(modelDirectoryHtml({}, [{ ...primary, id:'<unsafe"', name:'<unsafe>' }]), /data-model-profile="&lt;unsafe&quot;" disabled/);
console.log('PASS: grouped targets, stable profile choices, read failure protection and escaped actions');

assert.match(modelDirectoryHtml({ revision: "fixture" }, [{ ...primary, id: "legacy", wire_api: "chat" }]), /data-model-profile="legacy" disabled/);
assert.match(modelDirectoryHtml({ revision: "fixture" }, [{ ...primary, id: "legacy", wire_api: "chat" }]), /旧档位，需编辑协议/);

const identityProfiles=[{...primary,env_key:'FIXTURE_AUTH_A'},{...primary,id:'auth-b',env_key:'FIXTURE_AUTH_B'},{...primary,id:'other-model',model:'Second',env_key:'FIXTURE_AUTH_A'},{...primary,id:'old-chat',wire_api:'chat',env_key:'FIXTURE_AUTH_A'}];
const identityStatus={...status,current_draft:identityProfiles[0],revision:'fixture'};
assert.equal(configuredModels(identityStatus,identityProfiles).length,4,'authentication references are part of model identity');
const interfaces=configuredInterfaces(identityStatus,identityProfiles);
assert.equal(interfaces.length,3,'different protocol or authentication references never merge');
assert.deepEqual(interfaces[0].models,['Model','Second']);
assert.equal(interfaces[0].current,true);
assert.equal(interfaces[0].choices.length,2);
assert.equal(configuredInterfaces({...identityStatus,config_error:'invalid'},identityProfiles).some(i=>i.current),false);
const escaped=interfaceDirectoryHtml(identityStatus,[{...primary,name:'<unsafe>',env_key:'<ref>',provider_id:'<provider>',base_url:'https://example.invalid/"'}]);
assert.doesNotMatch(escaped,/<unsafe>|<ref>|<provider>/);
assert.match(escaped,/&lt;ref&gt;/);
assert.match(interfaceDirectoryHtml(identityStatus,[identityProfiles[3]]),/data-model-profile="old-chat" disabled/);
assert.match(modelDirectoryHtml(identityStatus,identityProfiles,true,'interfaces','"fixture'),/data-catalog-kind="interfaces"/);
assert.match(modelDirectoryHtml(identityStatus,identityProfiles,true,'interfaces','"fixture'),/value="&quot;fixture"/);
assert.match(modelDirectoryHtml(identityStatus,identityProfiles),/data-catalog-search/);
const searchMarkup=interfaceDirectoryHtml(identityStatus,identityProfiles);
const interfaceSearch=searchMarkup.match(/data-catalog-interface-search="([^"]*)"/)[1];
assert.match(interfaceSearch,/Provider/);assert.match(interfaceSearch,/Primary/);
assert.doesNotMatch(interfaceSearch,/\bModel\b|\bSecond\b/,'model names cannot grant an interface-wide match');
console.log('PASS: interface identity includes protocol and auth reference, preserves model choices, rejects false current targets, escapes search and actions');

// A result can arrive after search has hidden its interface. Exercise the same
// input binding on arrival, filtering, clearing, and invalidation.
const searchInput={value:'not-read-yet'},searchCount={textContent:''};
const serviceRows=[];
const configuredRow={dataset:{catalogSearch:'Fixture Primary FIXTURE_AUTH remote-target configured-only',catalogInterfaceSearch:'Fixture Primary FIXTURE_AUTH'},hidden:false,querySelectorAll:()=>serviceRows};
const otherRow={dataset:{catalogSearch:'Other OTHER_AUTH'},hidden:false,querySelectorAll:()=>[]};
const searchPanel={hidden:false,querySelectorAll:()=>[configuredRow,otherRow]};
const searchDirectory={catalogBound:true,querySelector:selector=>selector==='[data-catalog-query]'?searchInput:searchCount,querySelectorAll:()=>[searchPanel]};
bindModelDirectory(searchDirectory);
assert(configuredRow.hidden,'unread service models cannot match');
searchInput.value='remote-target';
serviceRows.push({dataset:{serviceModel:'remote-target'},hidden:false},{dataset:{serviceModel:'remote-other'},hidden:false});
searchDirectory.oninput();
assert.equal(configuredRow.hidden,false,'late service result becomes searchable');
assert.deepEqual(serviceRows.map(row=>row.hidden),[false,true]);assert(otherRow.hidden);
searchInput.value='configured-only';searchDirectory.oninput();
assert.equal(configuredRow.hidden,false,'configured models keep their interface reachable');
assert(serviceRows.every(row=>row.hidden),'configured-only matches hide unrelated service models');
searchInput.value='fixture_auth';searchDirectory.oninput();
assert.deepEqual(serviceRows.map(row=>row.hidden),[false,false],'interface reference search retains its models');
searchInput.value='';searchDirectory.oninput();assert.equal(configuredRow.hidden,false);assert.equal(otherRow.hidden,false);
assert.deepEqual(serviceRows.map(row=>row.hidden),[false,false]);
searchInput.value='remote-other';serviceRows.length=0;searchDirectory.oninput();
assert(configuredRow.hidden,'invalidated results leave no stale search match');assert.match(searchCount.textContent,/没有匹配/);
console.log('PASS: service model search arrival, narrowing, interface reference, clearing and invalidation');

// Exercise the controller contract separately from markup and service IPC.
const handlers = new Map(), calls = [];
let focused, confirmation = false;
const buttons = ['tools', 'models', 'extensions', 'prompts', 'services'].map(key => ({
  dataset: {modelView:key}, pressed:key === 'tools' ? 'true' : 'false',
  getAttribute() { return this.pressed; }, setAttribute(_, value) { this.pressed = value; },
  addEventListener(_, callback) { this.click = callback; },
  closest() { return this; }, focus() { focused = key; },
}));
const panels = buttons.map(button => ({dataset:{modelPanel:button.dataset.modelView}, hidden:button.pressed !== 'true'}));
const workspace = {
  dataset:{}, querySelector:()=>confirmation ? {} : null,
  querySelectorAll:selector=>selector === '[data-model-view]' ? buttons : panels,
  addEventListener:(name, callback)=>{ assert.ok(!handlers.has(name), 'binding must not add duplicate listeners'); handlers.set(name,callback); },
};
const bind = () => bindModelWorkspace(workspace, () => calls.push('services'), () => calls.push('extensions'), () => calls.push('prompts'));
bind();bind();
const key = (target, value, modifiers = {}) => {
  let prevented = false;
  handlers.get('keydown')({target, key:value, preventDefault:()=>{prevented=true;}, ...modifiers});
  return prevented;
};
const active = () => buttons.find(button=>button.pressed === 'true')?.dataset.modelView;
assert.equal(key(buttons[0], 'ArrowRight'),true);
assert.equal(active(),'models');assert.equal(focused,'models');
assert.equal(key(buttons[1], 'End'),true);
assert.equal(active(),'services');assert.equal(focused,'services');
buttons[4].click();
assert.deepEqual(calls,['services'],'current category must not reload its editor');
key(buttons[4],'ArrowRight');assert.equal(active(),'tools');
key(buttons[0],'ArrowLeft');assert.equal(active(),'services');
assert.deepEqual(calls,['services','services']);
key(buttons[4],'Home');assert.equal(active(),'tools');
for(const modifier of ['altKey','ctrlKey','metaKey','shiftKey','isComposing']) {
  assert.equal(key(buttons[0],'ArrowRight',{[modifier]:true}),false);
  assert.equal(active(),'tools');
}
assert.equal(key({closest:()=>null},'ArrowRight'),false,'text input arrow keys remain native');
confirmation=true;
key(buttons[0],'End');buttons[4].click();
assert.equal(active(),'tools');assert.equal(focused,'tools');
assert.deepEqual(calls,['services','services'],'confirmation blocks both keyboard and pointer selection');
confirmation=false;
key(buttons[0],'ArrowRight');key(buttons[1],'ArrowRight');
assert.equal(active(),'extensions');assert.equal(focused,'extensions');
assert.deepEqual(calls,['services','services','extensions']);
assert.equal(panels.filter(panel=>!panel.hidden).length,1);
assert.equal(panels.find(panel=>!panel.hidden).dataset.modelPanel,'extensions');
console.log('PASS: category keyboard navigation, focus, current-category no-op, input/IME/modifier preservation, confirmation protection and single binding');

// GW-02 需求原文是「配置目标与运行证据分开」：界面必须把「这里显示的是配置」与
// 「是否真能生成、跑的是哪个模型」分开放。这两句声明此前只存在于渲染函数里，
// 三个门禁脚本对它们零断言——删掉也不会变红。下面把声明连同它们不该出现的位置
// 一起钉住，判据是文案本身：改成含糊说法（例如把「不发起生成请求」删掉换成
// 「已就绪」）这里就红。
const declaredHtml = modelDirectoryHtml({ revision: 'fixture' }, profiles, true, 'interfaces');
assert.match(declaredHtml, /手动读取会访问所列地址，不发起生成请求/,
  '接口视图必须声明手动读取不发起生成请求，否则「配置目标」会被读成「已能生成」');
assert.match(declaredHtml, /认证仅显示变量名/,
  '接口视图必须声明认证只显示变量名，否则截图会被当成凭据已注入');
assert.match(modelDirectoryHtml({ revision: 'fixture' }, profiles, true, 'models'), /运行中的会话保持当前模型/,
  '模型视图必须声明改配置不影响运行中的会话，否则「配置目标」会被读成「当前运行模型」');
// 反向判据：没有可读档位时不许出现「配置目标」徽标——那是「已确实在用」的措辞，
// 空目录里给出它就是把没测量说成已生效。
const emptyHtml = modelDirectoryHtml({}, [], true, 'models');
assert.doesNotMatch(emptyHtml, /配置目标/, 'no readable profile must not be labelled as a configured target');
assert.match(emptyHtml, /尚未指定模型/, 'empty catalog must say so instead of implying a target');
console.log('PASS: configuration target stays separate from generation evidence (declarations pinned both ways)');

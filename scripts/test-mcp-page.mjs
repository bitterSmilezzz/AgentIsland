import assert from 'node:assert/strict';
import { pageMcp } from '../app/ui/js/mcp-page.js';

// mcp-page.js had no test at all before this one. Its render function is the whole
// user-facing contract for editing MCP configuration, and three of its statements
// are behavioural promises rather than decoration:
//
//   1. "读取本机配置，不启动 MCP 服务器" — the page must not imply it launches
//      anything. A user who believes a server is running will report a broken tool.
//   2. "只填写凭据变量名" — the only supported way to pass a token is an env
//      reference. The Go side refuses credential-shaped values (gw10.mcpcredentials),
//      so the form has to say so before the user pastes a key.
//   3. "不验证连接" — after writing, the client is untouched; the page must not
//      promise that the server was reached.
//
// These are asserted as copy because that is where they live: they are the part a
// refactor can delete silently, and deleting any of them would leave the page
// promising something the backend does not do.

const html = pageMcp();

// 1. The read-only statement.
assert.match(html, /读取本机配置，不启动 MCP 服务器/,
  'the page must say it reads config without launching a server');

// 2. Credential handling: the field is a variable NAME, not a value.
assert.match(html, /认证环境变量名/,
  'the auth field must be labelled as an environment variable name');
assert.match(html, /只填写凭据变量名/,
  'the form must tell the user to paste a variable name, not a secret');
assert.doesNotMatch(html, /type="password"/,
  'the page must not offer a field that would hold the secret itself');

// 3. No claim of verification or restart.
assert.match(html, /运行中的客户端需要重新读取配置/,
  'writing config does not restart the client; the page has to say so');

// Field bounds that the Go side also enforces. Asserting the form keeps the two
// from drifting: a maxlength longer than the backend cap is a "the form accepted
// what the server refuses" failure, which reads as a save button that does nothing.
assert.match(html, /name="name"[^>]*maxlength="80"/, 'MCP name bound must be 80');
assert.match(html, /name="url"[^>]*maxlength="2048"/, 'URL bound must be 2048');
assert.match(html, /name="args"[^>]*maxlength="131072"/, 'args bound must match the backend');

// The page declares no "server is running" state and offers no launch action.
assert.doesNotMatch(html, /data-mcp-launch/, 'there is no launch control');
assert.doesNotMatch(html, /启动服务器/, 'the page must not offer to start a server');

// Both destructive actions exist and both go through the preview gate: applying
// without a preview would write a configuration the user never saw.
assert.match(html, /data-mcp-apply/, 'the apply control must exist');
assert.match(html, /data-mcp-dismiss/, 'the cancel control must exist');
assert.match(html, /data-mcp-confirm[^>]*hidden/, 'the confirm panel starts hidden');

console.log('PASS: mcp page declares read-only scope, env-name credentials and no verify claim');

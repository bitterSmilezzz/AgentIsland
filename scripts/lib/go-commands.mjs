import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

const BRIDGE = 'go-desktop/internal/uiassets';

// goBridgeCommands returns every command name the Go desktop bridge dispatches.
//
// The invariant it protects: the interface calls a command the backend does not
// handle. Nothing throws — the UI catches and falls back — so the feature
// quietly disappears with no error anywhere. That is the "implemented but not
// wired" failure mode, and it is invisible to every other test.
//
// The scan is deliberately generous in what it accepts: a command the bridge
// handles in a shape this scan does not recognise only makes the set larger,
// never smaller. A command that is genuinely missing is what must be caught.
//
// Command names always contain an underscore; event kinds ("completed",
// "attention", …) never do. Requiring the underscore keeps the notifier's
// event-kind switch out of the command set.
export function goBridgeCommands(root) {
  const commands = new Set();
  for (const file of readdirSync(join(root, BRIDGE))) {
    if (!file.endsWith('.go') || file.endsWith('_test.go')) continue;
    const source = readFileSync(join(root, BRIDGE, file), 'utf8');
    for (const match of source.matchAll(/case ((?:"[a-z0-9_]+"\s*,?\s*)+):/g)) {
      for (const literal of match[1].matchAll(/"([a-z0-9_]+)"/g)) {
        if (literal[1].includes('_')) commands.add(literal[1]);
      }
    }
    for (const match of source.matchAll(/(?:request\.Cmd|command|cmd)\s*==\s*"([a-z0-9_]+)"/g)) {
      commands.add(match[1]);
    }
  }
  return commands;
}

// uiInvokedCommands returns every command the static interface calls.
export function uiInvokedCommands(root) {
  const directory = join(root, 'app/ui/js');
  const invoked = new Set();
  for (const file of readdirSync(directory)) {
    if (!file.endsWith('.js')) continue;
    const source = readFileSync(join(directory, file), 'utf8');
    for (const match of source.matchAll(/invoke\(\s*'([a-z0-9_]+)'/g)) invoked.add(match[1]);
  }
  return invoked;
}

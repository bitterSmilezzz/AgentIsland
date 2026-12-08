#!/bin/bash
# The packaged application must actually start, as an application.
#
# SUP-01's remaining gap was "a window is really raised in a graphical session":
# every other piece (argv, LaunchServices arguments, error mapping) was pinned,
# but nothing ever launched the bundle. This checks the three things that can be
# observed without a screenshot and without asking for Accessibility rights:
#   - the packaged binary reports the packaged build, not a source build;
#   - `open -a <bundle>` returns success, i.e. LaunchServices accepted it;
#   - the process is registered with the window server, so it is an
#     NSApplication rather than a headless process that merely did not exit.
# A real screenshot review is still a person's job; this does not claim it.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 2

fail() { printf 'FAILED: %s\n' "$1" >&2; exit 1; }

if [ "$(uname -s)" != Darwin ]; then
  echo "macOS is required to launch the application bundle." >&2
  exit 3
fi

out="${1:-.scratch/launch-check}"
case "$out" in /*) ;; *) out="$PWD/$out" ;; esac
rm -rf "$out"
bash scripts/package-app.sh --out "$out" >/dev/null 2>&1 || fail "the application bundle could not be built"
app="$out/AgentIsland.app"
[ -d "$app" ] || fail "package-app.sh reported success but produced no bundle"

binary="$app/Contents/MacOS/agentisland"
[ -x "$binary" ] || fail "the bundle has no executable"
version="$("$binary" --version 2>&1)"
case "$version" in
  *"(packaged)"*) ;;
  *) fail "the packaged binary did not report a packaged build: $version" ;;
esac

open -a "$app" || fail "open -a refused the bundle"
pid=
for _ in 1 2 3 4 5 6 7 8 9 10; do
  pid="$(pgrep -f "$app/Contents/MacOS" | head -1)"
  [ -n "$pid" ] && break
  sleep 1
done
[ -n "$pid" ] || fail "the application started but no process is running"

# A process that never became an application still has an pid; only the window
# server can say it registered. Ask System Events for the process by name.
bundle="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$app/Contents/Info.plist" 2>/dev/null)"
[ -n "$bundle" ] || { kill "$pid" 2>/dev/null; fail "the bundle declares no identifier"; }
registered="$(osascript -e "tell application \"System Events\" to get name of every process whose bundle identifier is \"$bundle\"" 2>&1)"
case "$registered" in
  *agentisland*) ;;
  *) kill "$pid" 2>/dev/null; fail "the process is not registered as an application: $registered" ;;
esac

kill "$pid" 2>/dev/null || true
rm -rf "$out"
printf "app launch: bundled binary reported %s, open accepted it, pid %s registered as an application\n" "$version" "$pid"
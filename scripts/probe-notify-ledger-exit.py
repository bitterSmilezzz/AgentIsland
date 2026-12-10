#!/usr/bin/env python3
"""Native observation of the notification ledger's graceful exit on macOS.

Why this exists: the unit gate proves the hook is registered, bounded and closes
instead of only flushing. It cannot prove that Wails actually reaches that hook
when the OS asks the app to terminate. That path is AppKit's
applicationShouldTerminate: -> cleanup() -> InvokeSync(shutdownTasks), and only a
real GUI process exercises it.

The probe builds an isolated binary through a Go overlay, so the production tree
is never modified. It starts no window and quits itself from the
ApplicationStarted event, then reports from PostShutdown (which runs inside
cleanup(), after the shutdown tasks) whether the ledger's generation stopped
advancing. Synthetic events here are written into a temporary HOME and settings
directory created by this script; nothing touches a real profile.

It is not a registered check: the gate above runs on CI, where there is no
window server, and the AppKit path can only be observed on an interactive Mac.

Two forms run and must disagree:
  with-hook     the hook closes the ledger, so generation stays put after exit
  without-hook  the close call is short-circuited, and a push after exit still
                advances generation regardless of the last saved generation

A single form would only show that a ledger exists; the pair is what shows the
hook is the thing that stops the writes.
"""
from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
MAIN = ROOT / "go-desktop/cmd/agentisland/main.go"
OPTIONS = ROOT / "go-desktop/cmd/agentisland/notify_shutdown.go"


def patch(text: str, old: str, new: str) -> str:
    if text.count(old) != 1:
        raise SystemExit(f"anchor is not unique in the source under test: {old[:60]!r}")
    return text.replace(old, new, 1)


def probe(parent: Path, *, remove_close: bool) -> str:
    folder = parent / ("without-hook" if remove_close else "with-hook")
    folder.mkdir()
    home = folder / "home"
    home.mkdir()
    settings = folder / "settings"
    settings.mkdir()
    source = patch(MAIN.read_text(encoding="utf-8"),
                   '"github.com/wailsapp/wails/v3/pkg/application"',
                   '"github.com/wailsapp/wails/v3/pkg/application"\n'
                   '\ttrace "github.com/wailsapp/wails/v3/pkg/events"')
    # No window: the probe is about the exit path, not the shell. PostShutdown
    # runs after the shutdown tasks, which is exactly the moment to ask whether
    # the ledger stopped.
    source = patch(source,
                   "\tapp := application.New(options)",
                   '''\toptions.Mac.ActivationPolicy = application.ActivationPolicyProhibited
\toptions.PostShutdown = func() {
\t\tbefore := api.TaskEvents.PersistenceStatus()
\t\tif err := api.TaskEvents.Push(events.Event{ID: "native-after-exit", AgentID: "codex", EventType: "completed"}); err != nil {
\t\t\tfmt.Println("PROBE post-shutdown push failed")
\t\t\treturn
\t\t}
\t\tafter := api.TaskEvents.PersistenceStatus()
\t\tfmt.Printf("PROBE_POST_SHUTDOWN %d %d %d %t\\n", before.Generation, before.SavedGeneration, after.Generation, before.Pending)
\t}
\tapp := application.New(options)''')
    source = patch(source,
                   "\tbindLiveMonitor(api, agentHomePath)",
                   '''\tapp.Event.OnApplicationEvent(trace.Common.ApplicationStarted, func(*application.ApplicationEvent) {
\t\tif err := api.TaskEvents.Push(events.Event{ID: "native-before-exit", AgentID: "codex", EventType: "completed"}); err != nil {
\t\t\tfmt.Println("PROBE startup push failed")
\t\t}
\t\tapp.Quit()
\t})''')
    probe_main = folder / "main.go"
    probe_main.write_text(source, encoding="utf-8")
    replacements = {str(MAIN): str(probe_main)}
    if remove_close:
        mutated = patch(OPTIONS.read_text(encoding="utf-8"),
                        "!queue.ClosePersistence(shutdownFlushTimeout)",
                        "false")
        target = folder / "notify_shutdown.go"
        target.write_text(mutated, encoding="utf-8")
        replacements[str(OPTIONS)] = str(target)
    overlay = folder / "overlay.json"
    overlay.write_text(json.dumps({"Replace": replacements}), encoding="utf-8")
    binary = folder / "AgentIslandExitProbe"
    build = subprocess.run(
        ["go", "-C", "go-desktop", "build", "-overlay", str(overlay), "-o", str(binary),
         "./cmd/agentisland"],
        cwd=ROOT, capture_output=True, text=True, timeout=300)
    if build.returncode != 0:
        raise SystemExit("probe build failed:\n" + build.stderr[-2000:])
    environment = {**os.environ, "HOME": str(home),
                   "XDG_CONFIG_HOME": str(home), "XDG_DATA_HOME": str(home)}
    run = subprocess.run(
        [str(binary), "--schedule-store", str(folder / "schedules.v1.json"),
         "--settings-dir", str(settings)],
        env=environment, capture_output=True, text=True, timeout=60)
    if run.returncode != 0:
        raise SystemExit(f"probe run failed with {run.returncode}:\n{run.stderr[-1500:]}")
    receipts = [line for line in run.stdout.splitlines() if line.startswith("PROBE_POST_SHUTDOWN ")]
    if len(receipts) != 1:
        raise SystemExit("the probe did not reach PostShutdown once:\n" + run.stdout[-1500:])
    fields = receipts[0].split()
    generation, saved, later = fields[1], fields[2], fields[3]
    # Only "does generation still advance after exit" is a stable signal. Whether
    # the asynchronous worker happened to publish before PostShutdown ran is a
    # scheduling race: the short-circuited form reports saved=0 or saved=1 from
    # run to run, so saved is printed but never asserted.
    if remove_close:
        if later != "2":
            raise SystemExit(f"the short-circuited form must keep accepting snapshots: {receipts[0]}")
    else:
        if later != generation:
            raise SystemExit(f"a closed ledger must not advance after exit: {receipts[0]}")
        if saved != generation:
            raise SystemExit(f"a closed ledger must be saved before exit returns: {receipts[0]}")
        ledger = json.loads((settings / "notify-ledger.json").read_text(encoding="utf-8"))
        if [event["id"] for event in ledger["pending"]] != ["native-before-exit"]:
            raise SystemExit(f"the exit snapshot is not what the ledger holds: {ledger}")
    return receipts[0]


def main() -> int:
    if sys.platform != "darwin":
        print("跳过：本探针只观测 macOS 的 AppKit 终止路径")
        return 0
    with tempfile.TemporaryDirectory(prefix="notify-exit-") as directory:
        parent = Path(directory)
        for remove_close in (False, True):
            print(("without-hook " if remove_close else "with-hook    ") + probe(parent, remove_close=remove_close))
    print("原生观测通过：安装退出钩子时账本在 AppKit 终止后不再接受快照，短路关闭时仍会继续写盘")
    return 0


if __name__ == "__main__":
    sys.exit(main())

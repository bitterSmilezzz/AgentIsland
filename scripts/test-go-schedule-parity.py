#!/usr/bin/env python3
"""Compare the native Rust and Go schedule readers on synthetic v1 stores."""

import argparse
import signal
import time
from datetime import datetime, timezone
import difflib
import json
import os
from pathlib import Path
import subprocess
import tempfile


def task(task_id, kind="once", *, state=None, **fields):
    record = {"id": task_id, "overlap": "skip", "spec": {"kind": kind, **fields}}
    if state is not None:
        record["state"] = state
    return record


def document(*tasks, schema=1, **fields):
    return json.dumps({"schema": schema, "tasks": tasks, **fields}, ensure_ascii=False).encode()


def fixtures():
    now = 1_773_556_200_000
    once = task("一次 <&>", target_ms=now + 90_000)
    yield "all-specs-states", "UTC", now, document(
        task("paused-first", state="paused", target_ms=now + 1),
        {**once, "fire_count": 2**64 - 1, "is_running": True,
         "run_id": "12345678-1234-1234-1234-123456789abc", "queued_overlaps": 5},
        task("later-hourly", "hourly", state="active", minute=53),
        task("daily", "daily", state="cancelled", hour=9, minute=30),
        task("weekly", "weekly", state="finished", weekday=1, hour=9, minute=0),
        task("budget", state="budget_exhausted", target_ms=now + 42),
        task("elapsed", target_ms=now), last_tick_ms=now - 50,
    ), 0
    yield "unicode-id", "UTC", now, document(task("a\u2028b\u2029c\\u2028", target_ms=now + 1)), 0
    yield "valid-surrogate-pair", "UTC", now, document(task("emoji-id", target_ms=now + 1)).replace(
        b"emoji-id", br"\uD83D\uDCC5"), 0
    yield "inactive-only", "UTC", now, document(task("paused", state="paused", target_ms=now + 1)), 0
    yield "missing", "UTC", now, None, 0
    yield "idle-saturation", "UTC", 2**63 - 1, document(), 0
    yield "month-and-year-rollover", "UTC", 1_798_761_590_000, document(
        task("hourly", "hourly", minute=0), task("daily", "daily", hour=0, minute=0),
        task("weekly", "weekly", weekday=5, hour=0, minute=0),
    ), 0
    late_leap_year = int(datetime(2040, 12, 31, 23, 59, tzinfo=timezone.utc).timestamp() * 1_000)
    yield "future-leap-year", "America/New_York", late_leap_year, document(
        task("hourly", "hourly", minute=0), task("daily", "daily", hour=0, minute=0),
    ), 0
    yield "new-york-gap", "America/New_York", 1_772_952_000_000, document(
        task("spring", "daily", hour=2, minute=30),
        task("spring-weekly", "weekly", weekday=7, hour=2, minute=30),
    ), 0
    for label, instant in (("before-fold", 1_793_507_400_000), ("at-first-fold", 1_793_511_000_000),
                           ("at-second-fold", 1_793_514_600_000)):
        yield label, "America/New_York", instant, document(
            task("hourly", "hourly", minute=30), task("daily", "daily", hour=1, minute=30),
        ), 0
    for label, zone, minute, instant in (
        ("quarter-hour-offset", "Asia/Kathmandu", 10, 1_768_198_500_000),
        ("half-hour-offset", "Australia/Adelaide", 10, 1_768_181_400_000),
        ("half-hour-fold", "Australia/Lord_Howe", 15, 1_791_038_700_000),
    ):
        yield label, zone, instant, document(task("hourly", "hourly", minute=minute)), 0
    for label, payload in (
        ("bad-json", b"{"), ("trailing-json", document() + b" null"),
        ("unpaired-surrogate", document(task("bad-id", target_ms=now + 1)).replace(b"bad-id", br"\uD800")),
        ("future-schema", document(schema=2)), ("duplicate-id", document(once, once)),
        ("missing-minute", document(task("hourly", "hourly"))),
        ("invalid-clock", document(task("weekly", "weekly", weekday=0, hour=0, minute=0))),
        ("invalid-run-id", document({**once, "run_id": "12345678-1234-1234-1234-123456789abc"})),
        ("queue-limit", document({**once, "queued_overlaps": 6})),
        ("null-counter", document({**once, "fire_count": None})),
        ("invalid-baseline", document(last_tick_ms="1")),
    ):
        yield label, "UTC", now, payload, 2


def verify(args):
    count = 0
    with tempfile.TemporaryDirectory(prefix="agentisland-schedule-parity-") as temp:
        for label, zone, now, payload, expected in fixtures():
            store = Path(temp) / label / "schedules.json"
            if payload is not None:
                store.parent.mkdir()
                store.write_bytes(payload)
            outputs = []
            for binary in (args.rust, args.go):
                result = subprocess.run(
                    [str(binary.resolve()), "--schedule-snapshot", "--schedule-store", str(store),
                     "--now", str(now)], capture_output=True, check=False, timeout=15,
                    env={**os.environ, "TZ": zone},
                )
                if result.returncode != expected:
                    raise AssertionError(f"{label} ({binary.name}) exited {result.returncode}, "
                                         f"expected {expected}: {result.stdout!r} {result.stderr!r}")
                if payload is None:
                    if store.parent.exists():
                        raise AssertionError(f"{label} ({binary.name}) created the store directory")
                elif set(store.parent.iterdir()) != {store} or store.read_bytes() != payload:
                    raise AssertionError(f"{label} ({binary.name}) modified the fixture or its directory")
                outputs.append(result.stdout)
            if outputs[0] != outputs[1]:
                rust, go = (json.dumps(json.loads(raw), indent=2, ensure_ascii=False).splitlines()
                            for raw in outputs)
                diff = "\n".join(difflib.unified_diff(rust, go, "Rust", "Go", lineterm=""))
                evidence = diff or f"Rust: {outputs[0]!r}\nGo: {outputs[1]!r}"
                raise AssertionError(f"{label} ({zone}) differs byte-for-byte\n{evidence}")
            count += 1
    print(f"{count} fixtures match byte-for-byte, including exit status and read-only checks")


def verify_daemon(args, store):
    """Run the real resident scheduler; it must fire, settle, and exit cleanly."""
    now = int(time.time() * 1000)
    store.write_text(json.dumps({"schema": 1, "last_tick_ms": now, "tasks": [
        {"id": "once", "overlap": "skip", "spec": {"kind": "once", "target_ms": now + 1500}},
    ]}), encoding="utf-8")
    process = subprocess.Popen([str(args.go), "--schedule-daemon", "--schedule-store", str(store)],
                               stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    fired = False
    try:
        deadline = time.monotonic() + 8
        while time.monotonic() < deadline:
            time.sleep(0.2)
            document = json.loads(store.read_text())
            task = document["tasks"][0]
            if task.get("fire_count") == 1 and not task["is_running"]:
                fired = True
                break
    finally:
        process.send_signal(signal.SIGTERM)
        output = process.communicate(timeout=10)[0]
    if not fired or process.returncode != 0:
        raise AssertionError(f"daemon did not settle cleanly: rc={process.returncode} {output}")
    # The closed daemon released the lifetime lock, so the store stays readable.
    probe = subprocess.run([str(args.go), "--schedule-snapshot", "--schedule-store", str(store),
                            "--now", str(now + 10_000)], capture_output=True, timeout=15)
    if probe.returncode != 0:
        raise AssertionError(f"store unusable after daemon exit: {probe.stderr!r}")
    print("Resident daemon fired a due task, settled it, and released its lock")

def verify_go_write(args, store):
    # The Go test writes through the store API, including the real lock and
    # atomic publication, then both public probes read the resulting bytes.
    expected = {
        "next_wake_ms": 34_200_000, "now_ms": 0, "schema": 1,
        "tasks": [
            {"fire_count": 7, "id": "旧任务<&>", "missed_count": 1,
             "next_occurrence_ms": 34_200_000, "spec": "Daily { hour: 9, minute: 30 }",
             "state": "Active"},
            {"fire_count": 0, "id": "next", "missed_count": 0, "next_occurrence_ms": 120_000,
             "spec": "Once { target_ms: 120000 }", "state": "Paused"},
        ],
    }
    raw = store.read_bytes()
    expected_output = (json.dumps(expected, ensure_ascii=False, separators=(",", ":"), sort_keys=True)
                       .encode() + bytes([10]))
    for binary in (args.rust, args.go):
        result = subprocess.run(
            [str(binary.resolve()), "--schedule-snapshot", "--schedule-store", str(store), "--now", "0"],
            capture_output=True, check=True, timeout=15, env={**os.environ, "TZ": "UTC"},
        )
        if result.stdout != expected_output or store.read_bytes() != raw:
            raise AssertionError(f"{binary.name} changed or misread the Go-written store")
    print("Rust and Go read the legacy store after Go publishes edits")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--rust", type=Path)
    parser.add_argument("--go", type=Path)
    args = parser.parse_args()
    if (args.rust is None) != (args.go is None):
        parser.error("provide both binaries or let the script build them")
    if args.rust is not None:
        verify(args)
    else:
        root = Path(__file__).resolve().parent.parent
        with tempfile.TemporaryDirectory(prefix="agentisland-go-build-") as temp:
            args.go = Path(temp) / "agentisland-core"
            metadata = subprocess.check_output(
                ["cargo", "metadata", "--locked", "--manifest-path", "app/src-tauri/Cargo.toml",
                 "--no-deps", "--format-version", "1"], cwd=root,
            )
            args.rust = Path(json.loads(metadata)["target_directory"]) / "debug" / "agentisland"
            subprocess.run(["cargo", "build", "--locked", "--manifest-path", "app/src-tauri/Cargo.toml",
                            "--bin", "agentisland"], cwd=root, check=True)
            subprocess.run(["go", "vet", "./..."], cwd=root / "go-core", check=True)
            subprocess.run(["go", "build", "-o", str(args.go), "./cmd/agentisland-core"],
                           cwd=root / "go-core", check=True)
            verify(args)
            store = Path(temp) / "go-written.json"
            subprocess.run(["go", "test", "-race", "-timeout", "60s", "./internal/schedule", "-args",
                            "-schedule-parity-store", str(store)], cwd=root / "go-core", check=True)
            verify_go_write(args, store)
            verify_daemon(args, Path(temp) / "daemon.json")
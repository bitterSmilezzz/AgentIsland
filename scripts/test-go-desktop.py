#!/usr/bin/env python3
"""Stage the static UI and verify the Go desktop shell's bridge."""

import json
import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parent.parent


def run(*command, cwd=None, env=None):
    print("+", " ".join(str(part) for part in command), flush=True)
    subprocess.run(command, cwd=cwd or ROOT, env=env, check=True)


def main():
    run("sh", "scripts/stage-go-ui.sh")
    run("node", "scripts/test-ui-shim-events.mjs")
    desktop = ROOT / "go-desktop"
    run("go", "test", "-count=1", "./chiefresource", "./sessioncatalog", "./sessionprobe", "./capabilities", "./mcp", "./internal/mcpconfig", "./projectauth", "./provider", "./remote", "./skills", "./skillspackage", "./workspaces", cwd=ROOT / "go-core")
    run("go", "vet", "./...", cwd=desktop)
    env = {**os.environ, "AGENTISLAND_GO_BROWSER_CHECK": str(ROOT / "scripts/automation/browser-check.mjs")}
    run("go", "test", "-count=1", "-v", "./...", cwd=desktop, env=env)
    # Stamp the release version so update_current_version reports a real
    # number instead of the "dev" placeholder of an unstamped build.
    tauri_conf = json.loads((ROOT / "app" / "src-tauri" / "tauri.conf.json").read_text())
    version = tauri_conf["version"]
    output = ROOT / ".scratch" / "round-go-desktop" / "agentisland"
    output.parent.mkdir(parents=True, exist_ok=True)
    run("go", "build", "-ldflags", "-X main.version=" + version, "-o", str(output), "./cmd/agentisland", cwd=desktop)
    size = output.stat().st_size
    binary = output.read_bytes()
    if version.encode() not in binary:
        raise SystemExit(f"version {version} was not stamped into the shell binary")
    print(f"Go desktop shell built ({size} bytes) with the staged UI embedded and version {version} stamped")
    return 0


if __name__ == "__main__":
    sys.exit(main())

#!/usr/bin/env python3
"""Rust/Go gateway parity: regenerate the fixtures from Rust, then compare.

The Rust implementation stays the reference until the Go rewrite finishes.
This gate regenerates every gateway fixture from the Rust sources, requires
the committed fixtures to match byte for byte, and runs the Go package
against the freshly generated cases.
"""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import subprocess
import sys
import tempfile


def run(command, cwd, env=None, check=True):
    result = subprocess.run(command, cwd=cwd, env=env, capture_output=True, text=True)
    if check and result.returncode != 0:
        sys.stderr.write(result.stdout)
        sys.stderr.write(result.stderr)
        raise SystemExit(f"{' '.join(command)} failed with {result.returncode}")
    return result


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--skip-rust", action="store_true",
                        help="only run the Go tests against the committed fixtures")
    args = parser.parse_args()

    root = Path(__file__).resolve().parents[1]
    committed = root / "go-core" / "gateway" / "testdata"
    if not committed.is_dir():
        raise SystemExit(f"missing fixture directory: {committed}")

    with tempfile.TemporaryDirectory(prefix="agentisland-gateway-fixture-") as temporary:
        generated = Path(temporary)
        environment = dict(os.environ)
        environment["AGENTISLAND_GATEWAY_FIXTURE_DIR"] = str(generated)

        if not args.skip_rust:
            # Prefer the offline registry; fall back to a normal run when the
            # crates are not cached yet. A missing cache is not a gate failure.
            offline = run([
                "cargo", "test", "--locked", "--offline",
                "--manifest-path", "app/src-tauri/Cargo.toml",
                "go_gateway_fixture",
            ], cwd=root, env=environment, check=False)
            if offline.returncode != 0:
                run([
                    "cargo", "test", "--locked",
                    "--manifest-path", "app/src-tauri/Cargo.toml",
                    "go_gateway_fixture",
                ], cwd=root, env=environment)

            produced = sorted(path.name for path in generated.glob("*.json"))
            expected = sorted(path.name for path in committed.glob("*.json"))
            if produced != expected:
                raise SystemExit(
                    f"fixture set drifted: rust produced {produced}, committed {expected}")
            for name in produced:
                if (generated / name).read_bytes() != (committed / name).read_bytes():
                    raise SystemExit(
                        f"{name} differs from the Rust output; regenerate and commit it")

        run(["go", "vet", "./..."], cwd=root / "go-core", env=environment)
        run(["go", "test", "-count=1", "./gateway/"], cwd=root / "go-core", env=environment)

    print("gateway parity: Rust fixtures and Go decisions agree")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

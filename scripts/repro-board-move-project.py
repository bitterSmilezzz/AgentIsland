#!/usr/bin/env python3
"""Reproduce {{SECRET_z2yejkdr}}: a drag into the project group is silently ignored.

This is a KNOWN-RED check. It is registered in the registry with no profile so it
never runs in ci/fast, and it is expected to fail until {{SECRET_z2yejkdr}} is fixed.
It calls the real Go entry point (tasks.WriteStore.BoardMoveProject) rather than
reading source text, so a fix cannot pass by editing a comment.

Run: python3 scripts/test-board-move-project-repro.py
"""
from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CORE = ROOT / "go-core"
PROBE_PATH = CORE / "tasks" / "zz_repro_board_move_project_test.go"

PROBE = '''package tasks

import (
	"path/filepath"
	"testing"
)

func TestReproBoardMoveProjectIntoTheGroup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.json")
	seed := Default()
	seed.Projects = []Project{{ID: "proj-one", Name: "Proj"}}
	seed.Tasks = []Task{{ID: "task-one", Title: "T"}}
	if err := (WriteStore{Path: path}).write(&seed); err != nil {
		t.Fatal(err)
	}
	loaded, err := (Store{Path: path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	projectID := "proj-one"
	data, err := (WriteStore{Path: path}).BoardMoveProject("task-one", ColumnQueued, &projectID, loaded.Revision, 42)
	if err != nil {
		t.Fatalf("RESULT: move was refused with an error: %v", err)
	}
	for _, task := range data.Tasks {
		if task.ID != "task-one" {
			continue
		}
		if task.ProjectID == nil || *task.ProjectID != projectID {
			t.Fatalf("RESULT: reported success but left ProjectID unchanged (%v)", task.ProjectID)
		}
		t.Log("RESULT: the task moved into the project group")
		return
	}
	t.Fatalf("RESULT: the task disappeared from the store")
}
'''


def run() -> tuple[bool, str]:
    """Run the probe through an overlay so the real module context is kept."""
    scratch = Path(tempfile.mkdtemp(dir=ROOT / ".scratch"))
    try:
        probe = scratch / "probe_test.go"
        probe.write_text(PROBE, encoding="utf-8")
        overlay = scratch / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {str(PROBE_PATH): str(probe)}}), encoding="utf-8")
        result = subprocess.run(
            ["go", "-C", str(CORE), "test", "-overlay", str(Path(os.environ["REPRO_OVERLAY"])) if os.environ.get("REPRO_OVERLAY") else str(overlay), "-count=1", "-v",
             "-run", "TestReproBoardMoveProjectIntoTheGroup", "./tasks/"],
            capture_output=True, text=True, timeout=180,
        )
        detail = ""
        for line in (result.stdout + result.stderr).splitlines():
            if "RESULT:" in line:
                detail = line.strip()
        return result.returncode == 0, detail or (result.stdout + result.stderr).strip()[-400:]
    finally:
        for item in scratch.iterdir():
            item.unlink()
        scratch.rmdir()


def main() -> int:
    passed, detail = run()
    if passed:
        print("PASS: a drag into the project group now moves the task.")
        print("      Fix is in place: delete this script, register the real case in a gate,")
        print("      and close {{SECRET_z2yejkdr}}.")
        return 0
    print("FAIL: {{SECRET_z2yejkdr}} is still present. A drag into the project group reports")
    print("      success and leaves the task's ProjectID unchanged, so the UI shows a")
    print("      move that did not happen and no error is surfaced.")
    print(f"      observed: {detail}")
    return 1


if __name__ == "__main__":
    sys.exit(main())

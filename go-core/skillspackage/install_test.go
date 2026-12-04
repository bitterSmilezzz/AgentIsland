package skillspackage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type rustInstallFixture struct {
	Preview  Preview
	Applied  Applied
	Receipt  Receipt
	Recovery Recovery
}

func rustInstallFixtures(t *testing.T) []rustInstallFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/install.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []rustInstallFixture
	if err := json.Unmarshal(data, &fixtures); err != nil || len(fixtures) != 2 {
		t.Fatalf("fixture: %v (%d rows)", err, len(fixtures))
	}
	return fixtures
}

func writeInstallSource(t *testing.T, source string, withScript bool, extra string) {
	t.Helper()
	putFile(t, filepath.Join(source, "SKILL.md"), rustFixtureSkill, 0o600)
	if err := os.MkdirAll(filepath.Join(source, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if withScript {
		putFile(t, filepath.Join(source, "scripts", "run.sh"), "exit 0\n", 0o700)
	}
	if extra != "" {
		putFile(t, filepath.Join(source, extra), "current", 0o600)
	}
}

func TestInstallAndUpdateMatchRust(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	fixtures := rustInstallFixtures(t)
	home := t.TempDir()
	source := filepath.Join(home, "source")
	writeInstallSource(t, source, true, "")
	store := NewStore(home)
	preview, err := store.PreviewDirectory(source, ToolCodex, 1)
	if err != nil {
		t.Fatal(err)
	}
	comparePreview(t, preview, fixtures[0].Preview)
	applied, err := store.Apply(preview.PlanID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Name != fixtures[0].Applied.Name || applied.Notice != fixtures[0].Applied.Notice {
		t.Fatalf("applied: %+v", applied)
	}
	compareReceipt(t, home, applied.ID, fixtures[0].Receipt)
	compareRecovery(t, store, fixtures[0].Recovery)

	if err := os.Remove(filepath.Join(source, "scripts", "run.sh")); err != nil {
		t.Fatal(err)
	}
	writeInstallSource(t, source, false, "new.txt")
	update, err := store.PreviewDirectory(source, ToolCodex, 3)
	if err != nil {
		t.Fatal(err)
	}
	comparePreview(t, update, fixtures[1].Preview)
	appliedUpdate, err := store.Apply(update.PlanID, 4)
	if err != nil {
		t.Fatal(err)
	}
	if appliedUpdate.Notice != fixtures[1].Applied.Notice {
		t.Fatalf("applied update: %+v", appliedUpdate)
	}
	compareReceipt(t, home, appliedUpdate.ID, fixtures[1].Receipt)
	compareRecovery(t, store, fixtures[1].Recovery)
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "fixture-skill", "new.txt")); err != nil {
		t.Fatalf("update not visible: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "fixture-skill", "scripts", "run.sh")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old file survived update: %v", err)
	}
}

func comparePreview(t *testing.T, got, want Preview) {
	t.Helper()
	if got.PlanID == "" {
		t.Fatal("preview has no plan id")
	}
	got.PlanID, want.PlanID = "", ""
	if !reflect.DeepEqual(got.Target, want.Target) {
		t.Fatalf("preview target mismatch: got %v want %v", got.Target, want.Target)
	}
	got.Target, want.Target = nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("preview mismatch: got %+v want %+v", got, want)
	}
}

func compareReceipt(t *testing.T, home, id string, want Receipt) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".agents", ".agentisland-skill-installs", id, "receipt.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got Receipt
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	got.ID, want.ID = "", ""
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("receipt mismatch: got %+v want %+v", got, want)
	}
}

func compareRecovery(t *testing.T, store *Store, want Recovery) {
	t.Helper()
	rows, err := store.Recoveries()
	if err != nil {
		t.Fatalf("recoveries: %+v %v", rows, err)
	}
	var got Recovery
	found := false
	for _, row := range rows {
		if row.CreatedMS == want.CreatedMS {
			got, found = row, true
			break
		}
	}
	if !found {
		t.Fatalf("recovery %d missing from %+v", want.CreatedMS, rows)
	}
	if len(got.Revision) != 64 {
		t.Fatalf("recovery revision is not a digest: %q", got.Revision)
	}
	// The revision hashes the random transaction id, so only its shape is
	// comparable across independent runs; the formula itself is covered by
	// TestRecoveriesDeriveAppliedStateAndRevision.
	got.Revision, want.Revision = "", ""
	got.ID, want.ID = "", ""
	if !reflect.DeepEqual(got.Target, want.Target) {
		t.Fatalf("recovery target mismatch: got %v want %v", got.Target, want.Target)
	}
	got.Target, want.Target = nil, nil
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("recovery mismatch: got %+v want %+v", got, want)
	}
}

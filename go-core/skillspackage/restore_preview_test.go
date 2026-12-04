package skillspackage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const rustFixtureSkill = "---\nname: fixture-skill\ndescription: Test a bounded local installation.\n---\nFixture instructions.\n"

type rustRestoreFixture struct {
	Receipt  Receipt
	Recovery Recovery
	Preview  Preview
	Applied  Applied
	After    Recovery
}

func rustRestoreFixtures(t *testing.T) []rustRestoreFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/restore-preview.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []rustRestoreFixture
	if err := json.Unmarshal(data, &fixtures); err != nil || len(fixtures) != 2 {
		t.Fatalf("fixture: %v (%d rows)", err, len(fixtures))
	}
	return fixtures
}

func (f rustRestoreFixture) prepare(t *testing.T) (home, live, records string) {
	t.Helper()
	home = t.TempDir()
	live = filepath.Join(home, ".agents", "skills", "fixture-skill")
	records = filepath.Join(home, ".agents", ".agentisland-skill-installs")
	putFile(t, filepath.Join(live, "SKILL.md"), rustFixtureSkill, 0o600)
	writeReceipt(t, records, f.Receipt.ID, f.Receipt)
	if f.Preview.Action == "restore" {
		putFile(t, filepath.Join(records, f.Receipt.ID, "package", "SKILL.md"), rustFixtureSkill, 0o600)
		putFile(t, filepath.Join(live, "script.sh"), "exit 0\n", 0o700)
		if err := os.Mkdir(filepath.Join(live, "empty"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return home, live, records
}

func TestRestorePreviewMatchesRust(t *testing.T) {
	if !platformGate(t) {
		return
	}
	for _, fixture := range rustRestoreFixtures(t) {
		t.Run(fixture.Preview.Action, func(t *testing.T) {
			home, live, _ := fixture.prepare(t)
			store := NewStore(home)
			rows, err := store.Recoveries()
			if err != nil || !reflect.DeepEqual(rows, []Recovery{fixture.Recovery}) {
				t.Fatalf("recovery: got %+v, want %+v (%v)", rows, fixture.Recovery, err)
			}
			got, err := store.RestorePreview(fixture.Recovery.ID, fixture.Recovery.Revision)
			if err != nil || !reflect.DeepEqual(got, fixture.Preview) {
				t.Fatalf("preview: got %+v, want %+v (%v)", got, fixture.Preview, err)
			}
			if contents, err := os.ReadFile(filepath.Join(live, "SKILL.md")); err != nil || string(contents) != rustFixtureSkill {
				t.Fatalf("preview changed the installed package: %v", err)
			}
			putFile(t, filepath.Join(live, "new.txt"), "later change", 0o600)
			if _, err := store.RestorePreview(fixture.Recovery.ID, fixture.Recovery.Revision); err == nil || err.Error() != "恢复对象已变化，请刷新记录" {
				t.Fatalf("stale preview: %v", err)
			}
		})
	}
}

func TestRestorePreviewBoundsTheSortedChanges(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	live := filepath.Join(home, ".agents", "skills", "fixture")
	records := filepath.Join(home, ".agents", ".agentisland-skill-installs")
	for i := 100; i >= 0; i-- {
		putFile(t, filepath.Join(live, fmt.Sprintf("file-%03d", i)), "x", 0o600)
	}
	tree, err := Scan(live)
	if err != nil {
		t.Fatal(err)
	}
	writeReceipt(t, records, fixtureID, Receipt{Schema: 1, ID: fixtureID, Name: "fixture", After: tree.Revision, Target: ToolCodex})
	store := NewStore(home)
	rows, err := store.Recoveries()
	if err != nil || len(rows) != 1 {
		t.Fatalf("recoveries: %+v %v", rows, err)
	}
	preview, err := store.RestorePreview(fixtureID, rows[0].Revision)
	if err != nil || preview.ChangeCount != 101 || len(preview.Changes) != 100 ||
		preview.Changes[0] != (Change{Path: "file-000", Kind: "removed"}) || preview.Changes[99].Path != "file-099" {
		t.Fatalf("bounded preview: %+v %v", preview, err)
	}
}

func TestRecoveriesRefuseSymlinkedToolRootAndInvalidReceipts(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	records := filepath.Join(home, ".agents", ".agentisland-skill-installs")
	outside := t.TempDir()
	revision, err := fixtureTree(t, filepath.Join(outside, "skills", "fixture"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	receipt := Receipt{Schema: 1, ID: fixtureID, Name: "fixture", After: revision, Target: ToolClaude}
	writeReceipt(t, records, fixtureID, receipt)
	store := NewStore(home)
	assertUnreadable := func() {
		t.Helper()
		rows, err := store.Recoveries()
		if err != nil || len(rows) != 1 || rows[0].State != "unreadable" {
			t.Fatalf("unexpected recoveries: %+v %v", rows, err)
		}
	}
	assertUnreadable()
	path := filepath.Join(records, fixtureID, "receipt.json")
	live := filepath.Join(home, ".agents", "skills", "fixture")
	if _, err := fixtureTree(t, live); err != nil {
		t.Fatal(err)
	}
	current, err := Scan(live)
	if err != nil {
		t.Fatal(err)
	}
	legacy := fmt.Sprintf(`{"schema":1,"id":%q,"name":"fixture","created_ms":1,"after":%q}`, fixtureID, current.Revision)
	putFile(t, path, legacy, 0o600)
	rows, err := store.Recoveries()
	if err != nil || len(rows) != 1 || rows[0].State != "applied" || rows[0].Target == nil || *rows[0].Target != ToolCodex {
		t.Fatalf("legacy receipt: %+v %v", rows, err)
	}
	for _, invalid := range []string{legacy + " {}", legacy[:len(legacy)-1] + `,"target":"other"}`, legacy[:len(legacy)-1] + `,"target":null}`} {
		putFile(t, path, invalid, 0o600)
		assertUnreadable()
	}
}

func putFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

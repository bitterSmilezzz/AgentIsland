package skillspackage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type rustEditFixture struct {
	Document EditDocument
	Preview  EditPreview
	Applied  Applied
}

func rustEditFixtures(t *testing.T) rustEditFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/edit.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture rustEditFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func installEditFixture(t *testing.T) (home, source string, store *Store, err error) {
	t.Helper()
	home = t.TempDir()
	source = filepath.Join(home, "source")
	putFile(t, filepath.Join(source, "SKILL.md"), rustFixtureSkill, 0o600)
	putFile(t, filepath.Join(source, "resource.txt"), "keep", 0o600)
	store = NewStore(home)
	preview, err := store.PreviewDirectory(source, ToolCodex, 1)
	if err != nil {
		return home, source, store, err
	}
	if _, err := store.Apply(preview.PlanID, 2); err != nil {
		return home, source, store, err
	}
	return home, source, store, nil
}

func TestEditReadPreviewAndSaveMatchRust(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	fixture := rustEditFixtures(t)
	home, _, store, err := installEditFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	inventory, err := store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	var entry SyncEntry
	for _, candidate := range inventory.Entries {
		if candidate.Name == "fixture-skill" {
			entry = candidate
		}
	}
	if entry.ID == "" {
		t.Fatalf("inventory: %+v", inventory)
	}
	document, err := store.EditRead(entry.ID, inventory.Generation, 3)
	if err != nil {
		t.Fatal(err)
	}
	got, want := document, fixture.Document
	got.Ticket, want.Ticket = "", ""
	if got.Tool != want.Tool || got.Name != want.Name || got.Body != want.Body || got.ExpiresMS != want.ExpiresMS {
		t.Fatalf("document: %+v want %+v", got, want)
	}
	preview, err := store.EditPreview(document.Ticket, "Edited body.\n", 4)
	if err != nil {
		t.Fatal(err)
	}
	comparePreview(t, preview.Preview, fixture.Preview.Preview)
	if preview.Before != fixture.Preview.Before || preview.After != fixture.Preview.After {
		t.Fatalf("edit text: %+v want %+v", preview, fixture.Preview)
	}
	applied, err := store.Apply(preview.Preview.PlanID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Name != fixture.Applied.Name || applied.Notice != fixture.Applied.Notice {
		t.Fatalf("applied: %+v want %+v", applied, fixture.Applied)
	}
	if got, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "fixture-skill", "SKILL.md")); err != nil || string(got) != "---\nname: fixture-skill\ndescription: Test a bounded local installation.\n---\nEdited body.\n" {
		t.Fatalf("saved body: %q (%v)", got, err)
	}
}

func TestEditPreservesFrontmatterResourcesAndRefusesDrift(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	home, _, store, err := installEditFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	inventory, err := store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	entry := inventory.Entries[0]
	document, err := store.EditRead(entry.ID, inventory.Generation, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EditPreview(document.Ticket, "Second body.\n", 4); err != nil {
		t.Fatal(err)
	}
	preview, err := store.EditPreview(document.Ticket, "Second body.\n", 4)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(preview.Preview.PlanID, 5); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, ".agents", "skills", "fixture-skill")
	if got, err := os.ReadFile(filepath.Join(target, "SKILL.md")); err != nil || string(got) != "---\nname: fixture-skill\ndescription: Test a bounded local installation.\n---\nSecond body.\n" {
		t.Fatalf("frontmatter was not preserved: %q (%v)", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(target, "resource.txt")); err != nil || string(got) != "keep" {
		t.Fatalf("resource changed: %q (%v)", got, err)
	}

	inventory, err = store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	document, err = store.EditRead(inventory.Entries[0].ID, inventory.Generation, 6)
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(target, "resource.txt"), "changed", 0o600)
	if _, err := store.EditPreview(document.Ticket, "Third body.\n", 7); err == nil || err.Error() != "技能包在编辑期间已变化，请保留草稿后重新读取" {
		t.Fatalf("drifted preview: %v", err)
	}
	if _, err := store.EditPreview(document.Ticket, "Third body.\n", 1800007); err == nil || err.Error() != "编辑读取已到期或时钟变化；请保留草稿后重新读取" {
		t.Fatalf("expired preview: %v", err)
	}
	if _, err := store.EditPreview(document.Ticket, "", 7); err == nil || err.Error() != "技能包在编辑期间已变化，请保留草稿后重新读取" {
		t.Fatalf("empty body should still check the tree: %v", err)
	}

	putFile(t, filepath.Join(target, "resource.txt"), "keep", 0o600)
	inventory, err = store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	document, err = store.EditRead(inventory.Entries[0].ID, inventory.Generation, 8)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EditPreview(document.Ticket, "api_key = abc123", 9); err == nil || err.Error() != "正文超过4 MiB或包含已识别凭据，未修改文件" {
		t.Fatalf("credential body: %v", err)
	}
	store.EditClose(document.Ticket)
	if _, err := store.EditPreview(document.Ticket, "Body.\n", 9); err == nil || err.Error() != "编辑已关闭，请重新打开正文" {
		t.Fatalf("closed ticket: %v", err)
	}
}

func TestEditReadRefusesStaleInventory(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	_, _, store, err := installEditFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	inventory, err := store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.EditRead(inventory.Entries[0].ID, "stale", 3); err == nil || err.Error() != "技能清单已更新，请刷新后选择" {
		t.Fatalf("stale generation: %v", err)
	}
	if _, err := store.EditRead("missing", inventory.Generation, 3); err == nil || err.Error() != "来源技能不可核实，请刷新清单" {
		t.Fatalf("missing source: %v", err)
	}
}

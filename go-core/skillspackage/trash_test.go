package skillspackage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type rustTrashFixture struct {
	Preview Preview
	Applied Applied
}

func rustTrashFixtures(t *testing.T) rustTrashFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/trash.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture rustTrashFixture
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func installTrashFixture(t *testing.T) (home string, store *Store, applied Applied, err error) {
	t.Helper()
	home = t.TempDir()
	source := filepath.Join(home, "source")
	putFile(t, filepath.Join(source, "SKILL.md"), rustFixtureSkill, 0o600)
	putFile(t, filepath.Join(source, "scripts", "run.sh"), "exit 0\n", 0o700)
	store = NewStore(home)
	preview, err := store.PreviewDirectory(source, ToolCodex, 1)
	if err != nil {
		return home, store, Applied{}, err
	}
	applied, err = store.Apply(preview.PlanID, 2)
	if err != nil {
		return home, store, Applied{}, err
	}
	return home, store, applied, nil
}

func TestTrashPreviewAndMoveMatchRust(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	fixture := rustTrashFixtures(t)
	home, store, applied, err := installTrashFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := store.TrashPreview(applied.ID, 5)
	if err != nil {
		t.Fatal(err)
	}
	comparePreview(t, preview, fixture.Preview)
	result, err := store.Trash(preview.PlanID, 6)
	if err != nil {
		t.Fatal(err)
	}
	if result.ID != applied.ID || result.Name != fixture.Applied.Name || result.Notice != fixture.Applied.Notice {
		t.Fatalf("applied: %+v want %+v", result, fixture.Applied)
	}
	entries, err := os.ReadDir(filepath.Join(home, ".Trash"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("trash entries: %v (%v)", entries, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", ".agentisland-skill-installs", applied.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("record still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "fixture-skill", "SKILL.md")); err != nil {
		t.Fatalf("installed skill changed: %v", err)
	}
	if _, err := store.Trash(preview.PlanID, 7); err == nil {
		t.Fatal("replayed trash succeeded")
	}
}

func TestTrashPreviewRejectsUnknownRecords(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	firstHome, store, applied, err := installTrashFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	_ = firstHome
	if _, err := store.TrashPreview("../outside", 3); err == nil || err.Error() != "本平台或记录标识不支持清理" {
		t.Fatalf("relative id: %v", err)
	}
	if _, err := store.TrashPreview(strings.ToUpper(applied.ID), 3); err == nil || err.Error() != "本平台或记录标识不支持清理" {
		t.Fatalf("uppercase id: %v", err)
	}

	home, store, applied, err := installTrashFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	records := filepath.Join(home, ".agents", ".agentisland-skill-installs", applied.ID)
	putFile(t, filepath.Join(records, "extra.txt"), "x", 0o600)
	if _, err := store.TrashPreview(applied.ID, 3); err == nil || err.Error() != "安装记录含额外内容，保留原件；请先在本机核对" {
		t.Fatalf("extra entry: %v", err)
	}

	home, store, applied, err = installTrashFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(home, ".agents", ".agentisland-skill-installs", applied.ID)
	putFile(t, filepath.Join(record, "receipt.json"), strings.Repeat("a", 4097), 0o600)
	if _, err := store.TrashPreview(applied.ID, 3); err == nil || err.Error() != "安装收据类型或大小不可核实，未移出" {
		t.Fatalf("oversized receipt: %v", err)
	}

	home, store, applied, err = installTrashFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	record = filepath.Join(home, ".agents", ".agentisland-skill-installs", applied.ID)
	outside := t.TempDir()
	putFile(t, filepath.Join(outside, "SKILL.md"), rustFixtureSkill, 0o600)
	if err := os.RemoveAll(filepath.Join(record, "package")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(record, "package")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.TrashPreview(applied.ID, 3); err == nil || err.Error() != "安装记录结构在核对中变化，未移出" {
		t.Fatalf("linked package: %v", err)
	}
}

func TestTrashRefusesChangedSymlinkedOrExpiredRecords(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	home, store, applied, err := installTrashFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := store.TrashPreview(applied.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Trash(preview.PlanID, 3+PlanTTL+1); err == nil || err.Error() != "清理预览到期或时钟变化，请重新预览" {
		t.Fatalf("expired: %v", err)
	}
	if _, err := store.Trash(preview.PlanID, 2); err == nil || err.Error() != "清理预览到期或时钟变化，请重新预览" {
		t.Fatalf("clock skew: %v", err)
	}
	putFile(t, filepath.Join(home, ".agents", ".agentisland-skill-installs", applied.ID, "receipt.json"), "{}", 0o600)
	if _, err := store.Trash(preview.PlanID, 4); err == nil || err.Error() != "安装记录或保留包已变化，请重新预览；未移入废纸篓" {
		t.Fatalf("changed record: %v", err)
	}

	home, store, applied, err = installTrashFixture(t)
	if err != nil {
		t.Fatal(err)
	}
	symlink := filepath.Join(home, ".Trash")
	outside := t.TempDir()
	if err := os.Symlink(outside, symlink); err != nil {
		t.Fatal(err)
	}
	preview, err = store.TrashPreview(applied.ID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Trash(preview.PlanID, 6); err == nil || err.Error() != "废纸篓不可用或权限不足，记录仍保留；未改目标技能" {
		t.Fatalf("linked trash: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", ".agentisland-skill-installs", applied.ID)); err != nil {
		t.Fatalf("record removed on refusal: %v", err)
	}
	if err := os.Remove(symlink); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Trash(preview.PlanID, 7); err != nil {
		t.Fatalf("retry after removing the link: %v", err)
	}
}

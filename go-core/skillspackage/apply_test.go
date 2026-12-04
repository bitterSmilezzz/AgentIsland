package skillspackage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func installPreview(store *Store, source string, now int64) (Preview, error) {
	return store.PreviewDirectory(source, ToolCodex, now)
}

func TestApplyRefusesStalePlans(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	home := t.TempDir()
	source := filepath.Join(home, "source")
	writeInstallSource(t, source, true, "")
	store := NewStore(home)
	preview, err := installPreview(store, source, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply("no-such-plan", 2); err == nil || err.Error() != "预览已失效，请重新预览" {
		t.Fatalf("unknown plan: %v", err)
	}
	if _, err := store.Apply(preview.PlanID, 300002); err == nil || err.Error() != "预览已到期或时钟变化，请重新预览" {
		t.Fatalf("expired plan: %v", err)
	}
	if _, err := store.Apply(preview.PlanID, 0); err == nil || err.Error() != "预览已到期或时钟变化，请重新预览" {
		t.Fatalf("clock skew: %v", err)
	}
	store.Cancel(preview.PlanID)
	if _, err := store.Apply(preview.PlanID, 2); err == nil || err.Error() != "预览已失效，请重新预览" {
		t.Fatalf("cancelled plan: %v", err)
	}
}

func TestApplyRefusesChangedSourceOrTarget(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	home := t.TempDir()
	source := filepath.Join(home, "source")
	writeInstallSource(t, source, true, "")
	store := NewStore(home)
	preview, err := installPreview(store, source, 1)
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(source, "new.txt"), "current", 0o600)
	if _, err := store.Apply(preview.PlanID, 2); err == nil || err.Error() != "来源技能已变化，请重新预览；未安装" {
		t.Fatalf("changed source: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "fixture-skill")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused apply still wrote the target: %v", err)
	}

	source2 := filepath.Join(home, "source2")
	writeInstallSource(t, source2, true, "")
	preview, err = installPreview(store, source2, 3)
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(home, ".agents", "skills", "fixture-skill", "SKILL.md"), "---\nname: fixture-skill\ndescription: other\n---\nOther.\n", 0o600)
	if _, err := store.Apply(preview.PlanID, 4); err == nil || err.Error() != "目标目录已变化，请重新预览；未安装" {
		t.Fatalf("changed target: %v", err)
	}
}

func TestPreviewRefusesIdenticalReservedAndOverfullTargets(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	home := t.TempDir()
	source := filepath.Join(home, "source")
	writeInstallSource(t, source, true, "")
	store := NewStore(home)
	preview, err := installPreview(store, source, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(preview.PlanID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PreviewDirectory(source, ToolCodex, 3); err == nil || err.Error() != "这个技能包与已安装文件一致，无需更新" {
		t.Fatalf("identical: %v", err)
	}

	reserved := filepath.Join(home, "reserved")
	putFile(t, filepath.Join(reserved, "SKILL.md"), "---\nname: synced\ndescription: Reserved.\n---\nBody.\n", 0o600)
	if _, err := store.PreviewDirectory(reserved, ToolClaude, 4); err == nil || err.Error() != "目标工具保留此名称，未安装；请使用其他技能名称" {
		t.Fatalf("reserved: %v", err)
	}

	records := filepath.Join(home, ".agents", ".agentisland-skill-installs")
	for i := 0; i < MaxRecords; i++ {
		if err := os.MkdirAll(filepath.Join(records, fmt.Sprintf("record-%03d", i)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	source3 := filepath.Join(home, "source3")
	putFile(t, filepath.Join(source3, "SKILL.md"), "---\nname: another-skill\ndescription: Another.\n---\nBody.\n", 0o600)
	preview, err = installPreview(store, source3, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(preview.PlanID, 6); err == nil || err.Error() != "恢复记录达到 100 项，安装暂停；请核对并将不再需要的记录移入废纸篓" {
		t.Fatalf("record cap: %v", err)
	}
}

func TestStageVerificationRejectsATamperedTree(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	directory := t.TempDir()
	root, err := openDirectory(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.MkdirAll(filepath.Join(directory, "package"), 0o700); err != nil {
		t.Fatal(err)
	}
	stage, err := openChild(root, "package", true)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	tree := Tree{Nodes: map[string]node{"SKILL.md": {bytes: []byte("body"), present: true}}}
	tree.Nodes["SKILL.md"] = node{bytes: []byte("body"), present: true}
	if err := stageTree(stage, tree); err == nil || err.Error() != "技能暂存校验失败，未发布" {
		t.Fatalf("tampered tree: %v", err)
	}
}

func TestSyncPreviewAndApplyMoveOneSkillBetweenTools(t *testing.T) {
	if !gateInstall(t) {
		return
	}
	home := t.TempDir()
	putFile(t, filepath.Join(home, ".agents", "skills", "alpha", "SKILL.md"), "---\nname: alpha\ndescription: Alpha.\n---\nBody.\n", 0o600)
	store := NewStore(home)
	inventory, err := store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory.Entries) != 1 || !inventory.Entries[0].Available {
		t.Fatalf("inventory: %+v %v", inventory, err)
	}
	entry := inventory.Entries[0]
	if _, err := store.SyncPreview(entry.ID, "stale", ToolClaude, 1); err == nil || err.Error() != "技能清单已更新，请刷新后重新选择来源" {
		t.Fatalf("stale generation: %v", err)
	}
	if _, err := store.SyncPreview("missing", inventory.Generation, ToolClaude, 1); err == nil || err.Error() != "来源技能不可核实，请刷新清单" {
		t.Fatalf("unknown source: %v", err)
	}
	if _, err := store.SyncPreview(entry.ID, inventory.Generation, ToolCodex, 1); err == nil || err.Error() != "来源与目标工具相同，无需同步" {
		t.Fatalf("same tool: %v", err)
	}
	preview, err := store.SyncPreview(entry.ID, inventory.Generation, ToolClaude, 1)
	if err != nil || preview.Action != "install" || preview.Source == nil || *preview.Source != ToolCodex || !strings.Contains(preview.Notice, "Codex → Claude Code") {
		t.Fatalf("sync preview: %+v %v", preview, err)
	}
	result, err := store.Apply(preview.PlanID, 2)
	if err != nil || !strings.Contains(result.Notice, "已同步至 Claude Code") {
		t.Fatalf("sync apply: %+v %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "alpha", "SKILL.md")); err != nil {
		t.Fatalf("sync target missing: %v", err)
	}
	rows, err := store.Recoveries()
	if err != nil || len(rows) != 1 || rows[0].Target == nil || *rows[0].Target != ToolClaude {
		t.Fatalf("sync record: %+v %v", rows, err)
	}

	putFile(t, filepath.Join(home, ".agents", "skills", "beta", "SKILL.md"), "---\nname: beta\ndescription: Beta.\n---\nBody.\n", 0o600)
	inventory, err = store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	var beta SyncEntry
	for _, candidate := range inventory.Entries {
		if candidate.Name == "beta" {
			beta = candidate
		}
	}
	putFile(t, filepath.Join(home, ".agents", "skills", "beta", "SKILL.md"), "---\nname: beta\ndescription: Beta changed.\n---\nBody.\n", 0o600)
	if _, err := store.SyncPreview(beta.ID, inventory.Generation, ToolClaude, 3); err == nil || err.Error() != "来源技能元数据已变化，请刷新清单" {
		t.Fatalf("changed source: %v", err)
	}
}

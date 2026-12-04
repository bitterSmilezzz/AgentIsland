package skillspackage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, home string, tool Tool, name string) {
	t.Helper()
	dir := filepath.Join(home, tool.directory(), "skills", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestInventoryListsAvailableSourcesPerTool(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	writeSkill(t, home, ToolCodex, "alpha")
	writeSkill(t, home, ToolClaude, "bash-helper")
	store := NewStore(home)
	inventory, err := store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory.Entries) != 2 || inventory.Entries[0].Tool != ToolCodex || inventory.Entries[1].Tool != ToolClaude {
		t.Fatalf("entries: %+v", inventory.Entries)
	}
	for _, entry := range inventory.Entries {
		if !entry.Available || entry.ID == "" || len(entry.ID) != 36 {
			t.Fatalf("available entry: %+v", entry)
		}
	}
	if len(inventory.Generation) != 36 {
		t.Fatalf("generation: %q", inventory.Generation)
	}
	if inventory.Notices == nil || inventory.Unavailable == nil {
		t.Fatal("empty collections must serialize as arrays, not null")
	}
	encoded, err := json.Marshal(inventory)
	if err != nil || !strings.Contains(string(encoded), "\"notices\":[]") {
		t.Fatalf("wire shape: %s %v", encoded, err)
	}
}

func TestInventoryRefusesLinksAndReservedNames(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	writeSkill(t, home, ToolClaude, "synced")
	writeSkill(t, home, ToolClaude, "keep")
	// A skill directory that is a symlink must not be followed.
	target := filepath.Join(home, "outside")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "SKILL.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".agents", "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(home, ".agents", "skills", "linked")); err != nil {
		t.Fatal(err)
	}
	// A directory without SKILL.md is not an installable candidate.
	if err := os.MkdirAll(filepath.Join(home, ".agents", "skills", "missing"), 0o700); err != nil {
		t.Fatal(err)
	}
	store := NewStore(home)
	inventory, err := store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory.Entries) != 3 {
		t.Fatalf("unexpected inventory: %+v", inventory.Entries)
	}
	for _, entry := range inventory.Entries {
		if entry.Name == "synced" {
			t.Fatalf("reserved name must be skipped: %+v", inventory.Entries)
		}
		switch entry.Name {
		case "keep":
			if !entry.Available {
				t.Fatalf("a real skill must stay available: %+v", entry)
			}
		default:
			if entry.Available || entry.ID != "" {
				t.Fatalf("unsafe candidate must stay unavailable: %+v", entry)
			}
		}
	}
	joined := strings.Join(inventory.Notices, "|")
	if !strings.Contains(joined, "保留或不受支持") {
		t.Fatalf("notices: %v", inventory.Notices)
	}
	for _, entry := range inventory.Entries {
		if entry.Available {
			continue
		}
		if !strings.Contains(entry.Notice, "缺少SKILL.md") {
			t.Fatalf("candidate notice: %+v", entry)
		}
	}
}

func TestInventoryReportsUnreadableRootAsUnavailable(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A regular file where the skills directory should be is unreadable as a root.
	if err := os.WriteFile(filepath.Join(home, ".agents", "skills"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewStore(home)
	inventory, err := store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory.Unavailable) != 1 || inventory.Unavailable[0] != ToolCodex {
		t.Fatalf("unavailable: %+v", inventory.Unavailable)
	}
	if len(inventory.Notices) != 1 || !strings.Contains(inventory.Notices[0], "没有推断为空") {
		t.Fatalf("notice: %v", inventory.Notices)
	}
}

func TestInventoryStopsAboveTheSourceCap(t *testing.T) {
	if !platformGate(t) {
		return
	}
	home := t.TempDir()
	root := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxSkills+1; i++ {
		if err := os.MkdirAll(filepath.Join(root, "skill-"+strings.Repeat("a", i%5)+"-"+itoa(i)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	store := NewStore(home)
	inventory, err := store.Inventory()
	if err != nil {
		t.Fatal(err)
	}
	if len(inventory.Unavailable) != 1 || !strings.Contains(inventory.Notices[0], "超过200项") {
		t.Fatalf("cap: %+v %v", inventory.Unavailable, inventory.Notices)
	}
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

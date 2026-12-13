package capabilities

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildFixture(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, dir := range []string{".codex/skills/sample", ".claude/skills/linked", ".agents/skills"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".codex/skills/sample/SKILL.md"), []byte("private skill content"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := "[mcp_servers.fixture]\n" +
		"command='private-command'\n" +
		"[mcp_servers.fixture.env]\n" +
		"TOKEN='private-value'\n" +
		"[mcp_servers.disabled_one]\n" +
		"url='https://example.invalid/mcp'\n" +
		"enabled=false\n"
	if err := os.WriteFile(filepath.Join(home, ".codex/config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestInventoryMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/inventory.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	home := buildFixture(t)
	got := InventoryAt(home, filepath.Join(home, ".codex"), "~/.codex")
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(got); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("inventory differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestInventoryNeverExportsPayloads(t *testing.T) {
	home := buildFixture(t)
	got := InventoryAt(home, filepath.Join(home, ".codex"), "~/.codex")
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private-command", "private-value", "private skill content", "TOKEN", "example.invalid"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("payload leaked: %s", forbidden)
		}
	}
}

func TestInventoryReportsBrokenConfigAsUnreadable(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex/config.toml"), []byte("broken = ["), 0o600); err != nil {
		t.Fatal(err)
	}
	got := InventoryAt(home, filepath.Join(home, ".codex"), "~/.codex")
	if len(got.Notices) != 1 || !strings.Contains(got.Notices[0], "不可读") {
		t.Fatalf("notices: %v", got.Notices)
	}
	if len(got.Items) != 0 {
		t.Fatalf("broken config produced items: %+v", got.Items)
	}
}

func TestInventoryRejectsScalarMCPServers(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".codex/config.toml"), []byte("mcp_servers = 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := InventoryAt(home, filepath.Join(home, ".codex"), "~/.codex")
	if len(got.Notices) != 1 || !strings.Contains(got.Notices[0], "结构不可读") {
		t.Fatalf("notices: %v", got.Notices)
	}
}

func TestSkillStatusDistinguishesMissingManifest(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".agents/skills/empty-skill"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := InventoryAt(home, filepath.Join(home, ".codex"), "~/.codex")
	if len(got.Items) != 1 || got.Items[0].Status != "缺少 SKILL.md" {
		t.Fatalf("items: %+v", got.Items)
	}
}

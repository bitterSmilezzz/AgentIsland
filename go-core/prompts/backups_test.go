package prompts

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupsMatchTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/backups.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	dir := t.TempDir()
	files := map[string]string{
		"instructions-11111111-1111-1111-1111-111111111111.md": "one",
		"instructions-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.md": "two",
		"stray.md":                   "no",
		"instructions-not-a-uuid.md": "no",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	backups, err := Backups(dir)
	if err != nil {
		t.Fatalf("backups: %v", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Backups []Backup `json:"backups"`
	}{Backups: backups}); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(buffer.String()) != strings.TrimSpace(string(want)) {
		t.Fatalf("backups differ\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestBackupsBoundTheDirectoryAndRejectSymlinks(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "absent")
	backups, err := Backups(missing)
	if err != nil || len(backups) != 0 {
		t.Fatalf("missing dir: %v %v", backups, err)
	}
	for index := 0; index < 205; index++ {
		name := "instructions-" + padHex(index) + "-1111-1111-1111-111111111111.md"
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Backups(dir); err == nil || !strings.Contains(err.Error(), "200") {
		t.Fatalf("oversized dir accepted: %v", err)
	}
	linkDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(linkDir, "real.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(linkDir, "instructions-22222222-2222-2222-2222-222222222222.md")
	if err := os.Symlink(filepath.Join(linkDir, "real.md"), target); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := Backups(linkDir); err == nil || !strings.Contains(err.Error(), "类型不可核实") {
		t.Fatalf("symlink accepted: %v", err)
	}
}

func TestBackupNameRejectsForeignShapes(t *testing.T) {
	valid := "instructions-11111111-1111-1111-1111-111111111111.md"
	if !BackupName(valid) {
		t.Fatalf("valid name rejected")
	}
	for _, name := range []string{
		"stray.md",
		"instructions-not-a-uuid.md",
		"instructions-11111111-1111-1111-1111-111111111111.txt",
		"11111111-1111-1111-1111-111111111111.md",
		"instructions-111111111111111111111111111111111111.md",
	} {
		if BackupName(name) {
			t.Fatalf("accepted %q", name)
		}
	}
}

// ClientBackups is the routing decision behind two product callers: the
// desktop command that lists one client's backups, and the instructions purge
// that names a client's backup directory. Getting it wrong writes or removes
// files under the wrong client, so every branch — including the refusals — is
// pinned here rather than left to the callers.
func TestClientBackupsRoutesKnownClientsAndRefusesGuesses(t *testing.T) {
	root := filepath.Join(t.TempDir(), "instruction-backups")
	home := t.TempDir()

	// An empty client means Codex: that is what the wire contract already said,
	// and the purge path passes the literal name.
	for _, client := range []string{"", "codex", "Codex"} {
		t.Setenv("CLAUDE_CONFIG_DIR", "")
		got, err := ClientBackups(root, client, home)
		if err != nil || got != root {
			t.Fatalf("client %q must resolve to the top-level directory, got %q %v", client, got, err)
		}
	}

	// Claude keeps its own subdirectory under the same root.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got, err := ClientBackups(root, "claude", home); err != nil || got != filepath.Join(root, "claude") {
		t.Fatalf("claude must resolve to its subdirectory, got %q %v", got, err)
	}

	// A custom Claude configuration directory means the backups are somewhere
	// this build cannot name: refuse instead of writing into the wrong place.
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "custom"))
	got, err := ClientBackups(root, "claude", home)
	if err == nil || got != "" {
		t.Fatalf("a custom Claude configuration directory must be refused, got %q %v", got, err)
	}
	if !strings.Contains(err.Error(), "未改写") {
		t.Fatalf("the refusal must say nothing was rewritten, got %v", err)
	}
	// The custom directory only concerns Claude: Codex still resolves.
	if got, err := ClientBackups(root, "codex", home); err != nil || got != root {
		t.Fatalf("the Claude override must not move the Codex directory, got %q %v", got, err)
	}

	// Without a home directory there is no place to put Claude's backups.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if got, err := ClientBackups(root, "claude", ""); err == nil || got != "" {
		t.Fatalf("claude without a home directory must be refused, got %q %v", got, err)
	}

	// An unknown client is a refusal, not a fallback onto Codex's directory.
	if got, err := ClientBackups(root, "gemini", home); err == nil || got != "" {
		t.Fatalf("an unknown client must be refused, got %q %v", got, err)
	}
}

func padHex(index int) string {
	digits := "0123456789abcdef"
	result := make([]byte, 8)
	for position := 7; position >= 0; position-- {
		result[position] = digits[index%16]
		index /= 16
	}
	return string(result)
}

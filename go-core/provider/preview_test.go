package provider

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPreviewBackupShowsChangesAndIdentical(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.toml")
	backups := filepath.Join(dir, "backups")
	os.MkdirAll(backups, 0o700)

	current := `model = "gpt-4o"
model_provider = "openai"

[mcp_servers.context7]
command = "context7"
`
	backup := `model = "gpt-4o-mini"
model_provider = "openai"

[mcp_servers.context7]
command = "context7"

[mcp_servers.web]
command = "web"
`
	os.WriteFile(target, []byte(current), 0o600)
	os.WriteFile(filepath.Join(backups, "config-1000.toml"), []byte(backup), 0o600)

	preview, err := PreviewBackup(target, backups, "config-1000.toml")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.Identical {
		t.Errorf("expected not identical")
	}
	if !preview.Writable {
		t.Errorf("expected writable")
	}
	if len(preview.McpChanges) != 1 {
		t.Errorf("expected 1 mcp change, got %d: %v", len(preview.McpChanges), preview.McpChanges)
	}
	if preview.Revision == preview.BackupRevision {
		t.Errorf("revisions should differ")
	}
	if len(preview.Current) != 5 || len(preview.Backup) != 5 {
		t.Errorf("expected 5 summary fields each, got %d and %d", len(preview.Current), len(preview.Backup))
	}
}

func TestPreviewBackupIdentical(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.toml")
	backups := filepath.Join(dir, "backups")
	os.MkdirAll(backups, 0o700)

	content := `model = "gpt-4o"
model_provider = "openai"
`
	os.WriteFile(target, []byte(content), 0o600)
	os.WriteFile(filepath.Join(backups, "config-2000.toml"), []byte(content), 0o600)

	preview, err := PreviewBackup(target, backups, "config-2000.toml")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !preview.Identical {
		t.Errorf("expected identical")
	}
}

func TestPreviewBackupRejectsBadName(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.toml")
	backups := filepath.Join(dir, "backups")
	os.MkdirAll(backups, 0o700)
	os.WriteFile(target, []byte("model = \"gpt-4o\"\n"), 0o600)

	_, err := PreviewBackup(target, backups, "not-a-valid-name")
	if err == nil {
		t.Errorf("expected error for bad name")
	}
}

func TestPreviewBackupRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "config.toml")
	backups := filepath.Join(dir, "backups")
	os.MkdirAll(backups, 0o700)
	os.WriteFile(target, []byte("model = \"gpt-4o\"\n"), 0o600)

	real := filepath.Join(dir, "real.toml")
	os.WriteFile(real, []byte("model = \"gpt-4o\"\n"), 0o600)
	link := filepath.Join(backups, "config-3000.toml")
	os.Symlink(real, link)

	_, err := PreviewBackup(target, backups, "config-3000.toml")
	if err == nil {
		t.Errorf("expected error for symlink")
	}
}

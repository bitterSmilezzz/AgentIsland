package provider

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanToolsUsesConfigExistence(t *testing.T) {
	dir := t.TempDir()
	result := ScanTools(dir)
	if len(result) != 1 || result[0].Tool != "codex" || result[0].Installed || result[0].ConfigPath == nil || *result[0].ConfigPath != filepath.Join(dir, "config.toml") {
		t.Fatalf("missing: %+v", result)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("model_provider = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	result = ScanTools(dir)
	if !result[0].Installed || result[0].Label != "Codex" {
		t.Fatalf("installed: %+v", result)
	}
}

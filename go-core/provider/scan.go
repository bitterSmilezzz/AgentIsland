package provider

import (
	"os"
	"path/filepath"
	"strings"
)

type ToolScan struct {
	Tool       string  `json:"tool"`
	Label      string  `json:"label"`
	Installed  bool    `json:"installed"`
	ConfigPath *string `json:"config_path"`
}

// ScanTools reports the same single Codex tool the Rust bridge scans.
func ScanTools(codexHome string) []ToolScan {
	if strings.TrimSpace(codexHome) == "" {
		if configured := strings.TrimSpace(os.Getenv("CODEX_HOME")); configured != "" {
			codexHome = configured
		} else if home, err := os.UserHomeDir(); err == nil {
			codexHome = filepath.Join(home, ".codex")
		}
	}
	path := filepath.Join(codexHome, "config.toml")
	info, err := os.Lstat(path)
	installed := err == nil && info.Mode().IsRegular()
	return []ToolScan{{Tool: "codex", Label: "Codex", Installed: installed, ConfigPath: &path}}
}

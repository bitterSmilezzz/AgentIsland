package config

import "path/filepath"

// AuditPathFor returns the journal path that belongs to a config file. Keeping
// it next to the config means the trail travels with the thing it describes.
func AuditPathFor(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "config.audit.jsonl")
}

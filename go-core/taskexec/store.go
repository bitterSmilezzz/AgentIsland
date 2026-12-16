package taskexec

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Config is the explicit authorization record: a task runs only when its id has
// an entry here with a non-empty command. A task without an entry never runs
// (the executor reports NotConfigured, which is abandoned — not a failure).
type Config struct {
	Argv           []string `json:"argv"`
	TimeoutMS      int64    `json:"timeout_ms,omitempty"`
	OutputCapBytes int      `json:"output_cap_bytes,omitempty"`
	GraceMS        int64    `json:"grace_ms,omitempty"`
}

// ConfigFileName is the opt-in command table beside the schedule store.
const ConfigFileName = "task-commands.json"

// LoadConfig reads the opt-in command table. A missing file is an empty table
// (no task runs). A corrupt file returns an error — the caller must refuse to
// run anything rather than silently treating it as empty.
func LoadConfig(path string) (map[string]Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Version int               `json:"version"`
		Tasks   map[string]Config `json:"tasks"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if cfg.Version != 1 {
		return nil, errors.New("task command config: unsupported version")
	}
	if cfg.Tasks == nil {
		cfg.Tasks = map[string]Config{}
	}
	return cfg.Tasks, nil
}

// SaveConfig writes the command table atomically (temp file + rename).
func SaveConfig(path string, tasks map[string]Config) error {
	if tasks == nil {
		tasks = map[string]Config{}
	}
	data, err := json.MarshalIndent(map[string]any{"version": 1, "tasks": tasks}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".task-commands-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}

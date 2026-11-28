package prompts

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Backup is one instruction backup the UI may list; only the name travels.
type Backup struct {
	Name string `json:"name"`
}

// BackupName accepts only the names this tool writes: instructions-<uuid>.md.
func BackupName(name string) bool {
	if !strings.HasPrefix(name, "instructions-") || !strings.HasSuffix(name, ".md") {
		return false
	}
	id := strings.TrimSuffix(strings.TrimPrefix(name, "instructions-"), ".md")
	return isUUID(id)
}

func isUUID(text string) bool {
	if len(text) != 36 {
		return false
	}
	for index, character := range text {
		switch index {
		case 8, 13, 18, 23:
			if character != '-' {
				return false
			}
		default:
			if (character >= '0' && character <= '9') || (character >= 'a' && character <= 'f') || (character >= 'A' && character <= 'F') {
				continue
			}
			return false
		}
	}
	return true
}

// Backups lists the instruction backups for one directory, bounded the way the
// Rust store is: 200 entries maximum, and a directory that cannot be read in
// full is an error rather than a silently short list.
func Backups(dir string) ([]Backup, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Backup{}, nil
	}
	if err != nil {
		return nil, errors.New("指令备份目录不可读")
	}
	result := []Backup{}
	for index, entry := range entries {
		if index == 200 {
			return nil, errors.New("指令备份目录超过 200 项，未删除历史")
		}
		if !BackupName(entry.Name()) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, errors.New("备份类型不可核实")
		}
		if !entry.IsDir() {
			result = append(result, Backup{Name: entry.Name()})
		}
	}
	if len(result) > 200 {
		return nil, errors.New("指令备份超过 200 项，未删除历史")
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

// ClientBackups resolves the backup directory for one client, mirroring the
// Rust store: Codex uses the top-level directory, Claude a subdirectory, and a
// custom Claude configuration directory is refused instead of guessed.
func ClientBackups(root, client, home string) (string, error) {
	switch strings.ToLower(client) {
	case "", "codex":
		return root, nil
	case "claude":
		if strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")) != "" {
			return "", errors.New("Claude Code 使用自定义配置目录，当前仅支持默认用户目录；未改写指令")
		}
		if home == "" {
			return "", errors.New("用户目录不可用")
		}
		return filepath.Join(root, "claude"), nil
	default:
		return "", errors.New("备份目标不受支持")
	}
}

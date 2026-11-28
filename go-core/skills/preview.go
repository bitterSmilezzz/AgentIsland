package skills

import (
	"errors"
	"path/filepath"
	"strings"

	"agentisland.local/core/capabilities"
	"agentisland.local/core/mcp"
)

// Operation is one activation toggle the user asked for.
type Operation struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// Preview is the read-only result of planning an operation: what would change
// and the handle the apply step must present back.
type Preview struct {
	Revision string `json:"revision"`
	PlanID   string `json:"plan_id"`
	Name     string `json:"name"`
	Before   bool   `json:"before"`
	After    bool   `json:"after"`
	Linked   bool   `json:"linked"`
}

// PreviewToggle validates the same edit that ApplyToggle will commit.
func PreviewToggle(configPath, home string, operation Operation, expectedRevision string) (Preview, error) {
	_, _, preview, err := planToggle(configPath, home, operation, expectedRevision)
	return preview, err
}

func planToggle(configPath, home string, operation Operation, expectedRevision string) (string, string, Preview, error) {
	if len(operation.ID) != 64 || !isHex(operation.ID) {
		return "", "", Preview{}, errors.New("Skill 标识不在支持范围")
	}
	original, err := mcp.ReadConfig(configPath)
	if err != nil {
		return "", "", Preview{}, err
	}
	skills, err := discover(home)
	if err != nil {
		return "", "", Preview{}, err
	}
	current := revision(original, skills)
	if current != expectedRevision {
		return "", "", Preview{}, errors.New("配置或 Skill 已变化，请刷新后重新预览")
	}
	document, err := parseSkills(original)
	if err != nil {
		return "", "", Preview{}, err
	}
	if !mcp.ConfigWritable(original) {
		return "", "", Preview{}, errors.New("配置含私有字段或未支持形式，拒绝备份和写入")
	}
	for _, skill := range skills {
		if skill.id == operation.ID {
			updated, before, err := patchToggle(original, configArray(document), skill, operation.Enabled)
			if err != nil {
				return "", "", Preview{}, err
			}
			return original, updated, Preview{
				Revision: current,
				PlanID:   hashString(current + "\n" + operation.ID + "\n" + boolWord(operation.Enabled)),
				Name:     skill.name, Before: before, After: operation.Enabled, Linked: skill.linked,
			}, nil
		}
	}
	return "", "", Preview{}, errors.New("所选 Skill 已不存在，请刷新")
}

func patchToggle(original string, entries []*capabilities.Value, skill localSkill, enabled bool) (string, bool, error) {
	entry, err := lookupEntry(entries, skill)
	if err != nil {
		return "", false, err
	}
	before := skillEnabled(entry)
	if before == enabled {
		return "", false, errors.New("Skill 配置无变化，未写入")
	}
	var updated string
	if entry != nil {
		updated, err = entry.Get("enabled").ReplaceBool(original, enabled)
		if err != nil {
			return "", false, errors.New("Skill 条目已变化")
		}
	} else {
		if len(entries) >= limit {
			return "", false, errors.New("Skills 配置达到上限，未写入")
		}
		path := strings.NewReplacer("\\", "\\\\", "\"", "\\\"").Replace(skill.canonical)
		updated = capabilities.AppendTable(original, "[[skills.config]]\npath = \""+path+"\"\nenabled = "+boolWord(enabled)+"\n")
	}
	if len(updated) > mcp.MaxConfigBytes {
		return "", false, errors.New("更新后配置超过限额")
	}
	if _, err := parseSkills(updated); err != nil {
		return "", false, err
	}
	return updated, before, nil
}

// lookupEntry resolves exactly one matching activation entry, including the
// logical path and aliases of the currently discovered skill.
func lookupEntry(entries []*capabilities.Value, skill localSkill) (*capabilities.Table, error) {
	var matched *capabilities.Table
	for _, value := range entries {
		entry := value.Table()
		candidate, _ := entry.Get("path").AsString()
		if candidate != skill.logical && candidate != skill.canonical {
			resolved, err := filepath.EvalSymlinks(candidate)
			if err != nil || resolved != skill.canonical {
				continue
			}
		}
		if matched != nil {
			return nil, errors.New("同一 Skill 的链接与目标有重复配置，请先在客户端核对")
		}
		matched = entry
	}
	return matched, nil
}

func configArray(document *capabilities.Table) []*capabilities.Value {
	return document.Get("skills").Table().Get("config").Array()
}

func skillEnabled(entry *capabilities.Table) bool {
	enabled, configured := entry.Get("enabled").AsBool()
	return enabled || !configured
}

func isHex(text string) bool {
	for _, character := range text {
		if (character >= '0' && character <= '9') || (character >= 'a' && character <= 'f') || (character >= 'A' && character <= 'F') {
			continue
		}
		return false
	}
	return true
}

func boolWord(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

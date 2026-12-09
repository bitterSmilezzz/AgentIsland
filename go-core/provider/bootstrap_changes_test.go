package provider

import (
	"fmt"
	"strings"
	"testing"
)

const dq = string(rune(34))

// An MCP section built from parts, so the fixture contains no escaped quotes.
func mcpSectionsWith(command string, names ...string) string {
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, "[mcp_servers."+name+"]"+"\n"+"command = "+dq+command+dq)
	}
	return strings.Join(parts, "\n")
}

// McpBackupChanges and SkillsBackupChanges are the "what will this overwrite"
// warning a user reads before restoring a backup. A restore replaces whole
// files, so an entry in the backup but not in the current config is about to be
// written back, and one only in the current config is about to disappear.
// Neither had a case of its own, so the directions of change and the two
// conservative fallbacks were unpinned.

func TestMcpBackupChangesNamesEveryDirectionOfChange(t *testing.T) {
	cases := []struct {
		name    string
		current string
		backup  string
		want    []string
	}{
		{"restored entry", mcpSectionsWith("c", "alpha"), mcpSectionsWith("c", "alpha", "beta"), []string{"beta · 恢复条目"}},
		{"removed entry", mcpSectionsWith("c", "alpha", "beta"), mcpSectionsWith("c", "alpha"), []string{"beta · 移除条目"}},
		{"changed entry", mcpSectionsWith("a", "alpha"), mcpSectionsWith("b", "alpha"), []string{"alpha · 还原条目内容"}},
		{"identical", mcpSectionsWith("c", "alpha"), mcpSectionsWith("c", "alpha"), nil},
		{"no mcp section", "model = 1", "model = 1", nil},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			got, err := McpBackupChanges(item.current, item.backup)
			if err != nil {
				t.Fatalf("refused a readable pair: %v", err)
			}
			if len(got) != len(item.want) {
				t.Fatalf("changes: %#v, want %#v", got, item.want)
			}
			for index := range item.want {
				if got[index] != item.want[index] {
					t.Fatalf("change %d: %q, want %q", index, got[index], item.want[index])
				}
			}
		})
	}
}

func TestMcpBackupChangesFallsBackWhenTheSectionIsNotATable(t *testing.T) {
	got, err := McpBackupChanges("mcp_servers = 7", mcpSectionsWith("c", "alpha"))
	if err != nil || len(got) != 1 || !strings.Contains(got[0], "未支持形式") {
		t.Fatalf("current-side fallback: %#v %v", got, err)
	}
	got, err = McpBackupChanges(mcpSectionsWith("c", "alpha"), "mcp_servers = 7")
	if err != nil || len(got) != 1 || !strings.Contains(got[0], "未支持形式") {
		t.Fatalf("backup-side fallback: %#v %v", got, err)
	}
}

func TestMcpBackupChangesCapsTheListAndSaysSo(t *testing.T) {
	names := make([]string, 0, 210)
	for index := 0; index < 210; index++ {
		names = append(names, fmt.Sprintf("s%03d", index))
	}
	got, err := McpBackupChanges("", mcpSectionsWith("c", names...))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(got) != 201 {
		t.Fatalf("capped list length: %d", len(got))
	}
	if !strings.Contains(got[len(got)-1], "仅列出前 200") {
		t.Fatalf("the cap was not announced: %q", got[len(got)-1])
	}
}

func TestMcpBackupChangesHidesNamesItCannotShowSafely(t *testing.T) {
	unsafe := "sk-" + strings.Repeat("x", 12)
	got, err := McpBackupChanges("", mcpSectionsWith("c", unsafe))
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("changes: %#v", got)
	}
	if strings.Contains(got[0], unsafe) {
		t.Fatalf("an unsafe name was echoed: %q", got[0])
	}
	if !strings.Contains(got[0], "不在安全预览范围") || !strings.Contains(got[0], "恢复条目") {
		t.Fatalf("a hidden name must still report the change: %q", got[0])
	}
}

func skillsEntry(name string, enabled bool) string {
	flag := "false"
	if enabled {
		flag = "true"
	}
	return "[[skills.config]]" + "\n" + "path = " + dq + "/s/" + name + "/SKILL.md" + dq + "\n" + "enabled = " + flag + "\n"
}

func TestSkillsBackupChangesDistinguishesEnableAndDisable(t *testing.T) {
	cases := []struct {
		name    string
		current string
		backup  string
		want    string
	}{
		{"restored as enabled", "[skills]", skillsEntry("alpha", true), "alpha · 恢复配置启用"},
		{"restored as disabled", "[skills]", skillsEntry("beta", false), "beta · 恢复配置停用"},
		{"override removed", skillsEntry("gamma", false), "[skills]", "gamma · 移除启停覆盖，恢复默认配置"},
		{"reversed to enabled", skillsEntry("delta", false), skillsEntry("delta", true), "delta · 还原为配置启用"},
		{"reversed to disabled", skillsEntry("epsilon", true), skillsEntry("epsilon", false), "epsilon · 还原为配置停用"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			got, err := SkillsBackupChanges(item.current, item.backup)
			if err != nil {
				t.Fatalf("refused a readable pair: %v", err)
			}
			if len(got) != 1 || got[0] != item.want {
				t.Fatalf("changes: %#v, want %q", got, item.want)
			}
		})
	}
	// An unchanged pair reports nothing: a preview that lists a change that will
	// not happen teaches the user to ignore the list.
	same := skillsEntry("zeta", true)
	if got, err := SkillsBackupChanges(same, same); err != nil || len(got) != 0 {
		t.Fatalf("identical configs produced changes: %#v %v", got, err)
	}
}

func TestSkillsBackupChangesFallsBackOnAnUnsupportedShape(t *testing.T) {
	got, err := SkillsBackupChanges("[skills]"+"\n"+"config = 7", skillsEntry("a", true))
	if err != nil || len(got) != 1 || !strings.Contains(got[0], "不在摘要范围") {
		t.Fatalf("fallback: %#v %v", got, err)
	}
}

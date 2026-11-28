package skills

import (
	"errors"

	"agentisland.local/core/mcp"
	"agentisland.local/core/provider"
)

// ApplyToggle revalidates the plan and the skill's current metadata before
// submitting the updated configuration to the guarded writer.
func ApplyToggle(target, home, backups string, operation Operation, expectedRevision, planID string, nowMS int64) (mcp.Applied, error) {
	if !provider.IsCodexConfigTarget(target) {
		return mcp.Applied{}, errors.New("拒绝写入非 Codex 配置路径")
	}
	original, updated, preview, err := planToggle(target, home, operation, expectedRevision)
	if err != nil {
		return mcp.Applied{}, err
	}
	if preview.PlanID != planID {
		return mcp.Applied{}, errors.New("Skill 操作与预览不一致，请重新预览")
	}
	current, err := mcp.ReadConfig(target)
	if err != nil {
		return mcp.Applied{}, err
	}
	observed, err := discover(home)
	if err != nil {
		return mcp.Applied{}, err
	}
	if revision(current, observed) != expectedRevision {
		return mcp.Applied{}, errors.New("配置或 Skill 已变化，未写入")
	}
	return mcp.CommitText(target, backups, original, updated, provider.ConfigRevision(original), nowMS,
		"Skills 配置已写入；请重启 Codex 核对加载，技能文件未改动。")
}

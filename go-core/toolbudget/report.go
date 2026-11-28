// Package toolbudget renders and edits per-tool token budgets stored in settings.
package toolbudget

import (
	"agentisland.local/core/settings"
	"errors"
)

const maxBudget = 1_000_000_000

// Profile is one monitored tool identity shown in the budget panel.
type Profile struct {
	ID   string
	Name string
}

// Row is one line in the tool budget report (camelCase on the wire).
type Row struct {
	AgentID string `json:"agentId"`
	Name    string `json:"name"`
	Budget  int64  `json:"budget"`
	Used    *int64 `json:"used"`
	Source  string `json:"source"`
	Status  string `json:"status"`
}

// Report mirrors the Rust ToolBudgetReport payload.
type Report struct {
	Rows          []Row `json:"rows"`
	AlertsEnabled bool  `json:"alertsEnabled"`
}

// Usage maps agent ids to rolling 24h net token samples when known.
type Usage map[string]*int64

func disabled(settings settings.Settings, id string) bool {
	for _, agent := range settings.DisabledAgents {
		if agent == id {
			return true
		}
	}
	return false
}

func status(used *int64, budget int64) string {
	if budget == 0 {
		return "unset"
	}
	if used == nil {
		return "unavailable"
	}
	u := *used
	if u < 0 {
		u = 0
	}
	ratio := float64(u) / float64(budget)
	if ratio >= 1 {
		return "exceeded"
	}
	if ratio >= 0.8 {
		return "warning"
	}
	return "normal"
}

// Build assembles the list response from settings, profiles and optional usage.
func Build(cfg settings.Settings, profiles []Profile, usage Usage) Report {
	if usage == nil {
		usage = Usage{}
	}
	rows := make([]Row, 0, len(profiles))
	for _, profile := range profiles {
		budget := cfg.ToolTokenBudgets[profile.ID]
		enabled := !disabled(cfg, profile.ID)
		var used *int64
		source := "unavailable"
		if !enabled {
			source = "disabled"
		} else if sample, ok := usage[profile.ID]; ok && sample != nil {
			value := *sample
			if value < 0 {
				value = 0
			}
			used = &value
			source = "local"
		}
		rows = append(rows, Row{
			AgentID: profile.ID,
			Name:    profile.Name,
			Budget:  budget,
			Used:    used,
			Source:  source,
			Status:  status(used, budget),
		})
	}
	return Report{Rows: rows, AlertsEnabled: cfg.BudgetAlertEnabled}
}

// Set applies a compare-and-set budget edit and persists settings when store is non-nil.
func Set(store settings.Store, profiles []Profile, id string, budget, expected int64) (settings.Settings, error) {
	known := false
	for _, profile := range profiles {
		if profile.ID == id {
			known = true
			break
		}
	}
	if !known {
		return settings.Settings{}, errors.New("未识别的工具，请刷新后重试")
	}
	if budget < 0 || budget > maxBudget {
		return settings.Settings{}, errors.New("预算需为 0 至 1,000,000,000 的整数")
	}
	cfg := store.Load()
	current := cfg.ToolTokenBudgets[id]
	if current != expected {
		return settings.Settings{}, errors.New("预算已在其他窗口修改；刷新后核对，或取消草稿读取当前值")
	}
	if current == budget {
		return cfg, nil
	}
	if budget > 0 && current == 0 && len(cfg.ToolTokenBudgets) >= 128 {
		return settings.Settings{}, errors.New("工具预算已达容量上限，请先取消不需要的预算")
	}
	next := cfg
	if next.ToolTokenBudgets == nil {
		next.ToolTokenBudgets = map[string]int64{}
	} else {
		copyMap := make(map[string]int64, len(next.ToolTokenBudgets))
		for k, v := range next.ToolTokenBudgets {
			copyMap[k] = v
		}
		next.ToolTokenBudgets = copyMap
	}
	if budget == 0 {
		delete(next.ToolTokenBudgets, id)
	} else {
		next.ToolTokenBudgets[id] = budget
	}
	next = next.Normalized()
	if err := store.Save(next); err != nil {
		return settings.Settings{}, errors.New("预算未保存，请检查本地设置的写入权限后重试")
	}
	return next, nil
}

package tasks

import (
	"sort"

	"agentisland.local/core/agents"
)

// AttentionItem is one compact projection of a run that needs a human.
type AttentionItem struct {
	TaskID      string         `json:"task_id"`
	RunID       string         `json:"run_id"`
	AttentionID *string        `json:"attention_id"`
	Label       string         `json:"label"`
	Title       string         `json:"title"`
	Detail      *string        `json:"detail"`
	AgentID     *string        `json:"agent_id"`
	Target      *agents.Target `json:"target"`
	Failure     bool           `json:"failure"`
	Observed    bool           `json:"observed"`
}

// AttentionSummary is the projection the island and badge read.
type AttentionSummary struct {
	Revision    uint64         `json:"revision"`
	Total       int            `json:"total"`
	HumanCount  int            `json:"human_count"`
	FailedCount int            `json:"failed_count"`
	First       *AttentionItem `json:"first"`
}

func kindInfo(kind string) (int, string) {
	switch kind {
	case "answer":
		return 0, "待回答"
	case "plan_approval":
		return 1, "确认方案"
	case "result_review":
		return 2, "验收结果"
	case "confirmation":
		return 3, "需要确认"
	default:
		return 3, "需要确认"
	}
}

// Summarize counts runs, not rows or gates: one run can carry several open
// attentions, and malformed data can point several tasks at one run. Both
// must count once, so runs are deduplicated and ownership is checked.
func Summarize(data Data) AttentionSummary {
	type entry struct {
		priority int
		updated  int64
		taskID   string
		item     AttentionItem
	}
	items := []entry{}
	counted := map[string]bool{}
	for _, task := range data.Tasks {
		if task.ArchivedMS != nil {
			continue
		}
		if task.CurrentRunID == nil {
			continue
		}
		var run *Run
		for index := range data.Runs {
			if data.Runs[index].ID == *task.CurrentRunID {
				run = &data.Runs[index]
				break
			}
		}
		if run == nil || run.TaskID != task.ID || counted[run.ID] {
			continue
		}
		counted[run.ID] = true
		var gate *Attention
		gatePriority := 0
		for index := range data.Attentions {
			attention := &data.Attentions[index]
			if attention.RunID != run.ID || attention.State != "open" {
				continue
			}
			priority, _ := kindInfo(attention.Kind)
			if gate == nil || priority < gatePriority || (priority == gatePriority && attention.ID < gate.ID) {
				gate = attention
				gatePriority = priority
			}
		}
		priority := 0
		label := ""
		switch {
		case gate != nil:
			priority, label = kindInfo(gate.Kind)
		case run.Status == "waiting":
			priority, label = 4, "等待处理"
		case run.Status == "failed":
			priority, label = 5, "执行失败"
		default:
			counted[run.ID] = false
			continue
		}
		var detail *string
		if gate != nil && gate.ArtifactID != nil {
			for _, artifact := range data.Artifacts {
				if artifact.ID == *gate.ArtifactID {
					value := truncateRunes(artifact.Title, 140)
					detail = &value
					break
				}
			}
		}
		var source *Source
		if run.Source != nil {
			source = run.Source
		} else if task.Source != nil {
			source = task.Source
		}
		var agentID *string
		var target *agents.Target
		if source != nil {
			value := source.AgentID
			agentID = &value
			if resolved, err := agents.StoredTarget(source.AgentID, source.ThreadID); err == nil {
				target = resolved
			}
		}
		item := AttentionItem{
			TaskID: task.ID, RunID: run.ID, AttentionID: nil, Label: label,
			Title: truncateRunes(task.Title, 140), Detail: detail, AgentID: agentID,
			Target: target, Failure: run.Status == "failed" && gate == nil,
			Observed: gate != nil && gate.Observed,
		}
		if gate != nil {
			value := gate.ID
			item.AttentionID = &value
		}
		items = append(items, entry{priority: priority, updated: task.UpdatedMS, taskID: task.ID, item: item})
	}
	// Ordering is priority first, then "who changed most recently", where
	// "recently" is the wall clock each write recorded. That clock is the caller's:
	// a system sleep that jumps time forward, or a user who sets it back, makes
	// UpdatedMS lie about which change came later. This package has no monotonic
	// sequence of its own, so it sorts what it was given rather than inventing an
	// order it cannot prove. The gap is recorded in docs/spec/待决项对照.md (SUP-02):
	// introducing a sequence means deciding who increments it, where it lives, and
	// how it continues across restarts -- a decision, not a fix to make here.
	sort.Slice(items, func(a, b int) bool {
		left := items[a]
		right := items[b]
		if left.priority != right.priority {
			return left.priority < right.priority
		}
		if left.updated != right.updated {
			return left.updated > right.updated
		}
		return left.taskID < right.taskID
	})
	total := len(items)
	failed := 0
	for _, entry := range items {
		if entry.item.Failure {
			failed++
		}
	}
	var first *AttentionItem
	if total > 0 {
		value := items[0].item
		first = &value
	}
	return AttentionSummary{
		Revision: data.Revision, Total: total, HumanCount: total - failed,
		FailedCount: failed, First: first,
	}
}

func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

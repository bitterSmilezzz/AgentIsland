package audit

import (
	"fmt"
	"strings"
	"time"
)

type Event struct {
	ID        string  `json:"id"`
	AgentID   string  `json:"agent_id"`
	AgentName string  `json:"agent_name"`
	EventType string  `json:"event_type"`
	Timestamp int64   `json:"timestamp"`
	Message   *string `json:"message"`
	Detail    *string `json:"detail"`
	Duration  float64 `json:"duration"`
}

func compact(value int64) string {
	if value < 0 {
		value = 0
	}
	switch {
	case value >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(value)/1_000_000_000)
	case value >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(value)/1_000_000)
	case value >= 10_000:
		return fmt.Sprintf("%.1fk", float64(value)/1000)
	default:
		return fmt.Sprintf("%d", value)
	}
}

func costText(cost float64) string {
	if cost <= 0 {
		return "$0.00"
	}
	if cost < 0.01 {
		return "<$0.01"
	}
	return fmt.Sprintf("$%.2f", cost)
}

func cell(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(text, "|", "\\|"), "\r", " "), "\n", " ")
}

func durationText(seconds float64) string {
	total := int64(seconds + 0.5)
	if total >= 60 {
		return fmt.Sprintf("%d分%d秒", total/60, total%60)
	}
	return fmt.Sprintf("%d秒", total)
}

func eventTypeText(kind string) string {
	switch kind {
	case "attention":
		return "待确认"
	case "costSpike":
		return "熔断告警"
	case "question":
		return "待回答"
	case "failure":
		return "失败"
	case "review":
		return "待审查"
	case "schedule":
		return "调度"
	case "chief":
		return "Chief 消息"
	default:
		return "任务完成"
	}
}

func eventSummary(event Event) string {
	if event.Message != nil && *event.Message != "" {
		return *event.Message
	}
	switch event.EventType {
	case "attention":
		return event.AgentName + " 等待确认操作"
	case "costSpike":
		return "⚠️ " + event.AgentName + " 资源/Token 消耗突增"
	case "question":
		return event.AgentName + " 提问待回答"
	case "failure":
		return "✗ " + event.AgentName + " 任务失败"
	case "review":
		return event.AgentName + " 等待审查"
	case "schedule":
		return event.AgentName + " 调度提醒"
	case "chief":
		return event.AgentName + " Chief 消息"
	default:
		return fmt.Sprintf("%s 任务完成 (%s)", event.AgentName, durationText(event.Duration))
	}
}

// Markdown mirrors the Rust audit report layout and wording.
func Markdown(snapshots []Snapshot, history []Event, grandTotal *Usage, now time.Time) Export {
	var md strings.Builder
	md.WriteString("# AgentIsland 智能体运维与 Token 消耗审计报告\n\n")
	md.WriteString("- **生成时间**：" + timestampText(now) + "\n")
	md.WriteString(fmt.Sprintf("- **监控智能体总数**：%d 个\n", len(snapshots)))
	running := 0
	working := 0
	listedTokens := int64(0)
	listedCost := 0.0
	for _, snap := range snapshots {
		if snap.PID != nil {
			running++
		}
		if snap.Level == "working" {
			working++
		}
		if snap.TokenUsage != nil {
			listedTokens += snap.TokenUsage.Tokens24h
			listedCost += snap.TokenUsage.Cost24h
		}
	}
	totalTokens, totalCost := listedTokens, listedCost
	if grandTotal != nil {
		totalTokens, totalCost = grandTotal.Tokens24h, grandTotal.Cost24h
	}
	md.WriteString(fmt.Sprintf("- **在线运行中**：%d 个 (其中 %d 个工作中)\n", running, working))
	md.WriteString("- **24h Token 消耗**：" + compact(totalTokens) + " tokens")
	if totalCost > 0 {
		md.WriteString(" (" + costText(totalCost) + ")")
	}
	md.WriteString("\n")
	unmeasured := 0
	for _, snap := range snapshots {
		if snap.TokenUsage == nil {
			unmeasured++
		}
	}
	if unmeasured > 0 {
		md.WriteString(fmt.Sprintf("  ·  其中 %d 个智能体**本轮没取到用量**（不计入上面的合计，表里标 `—`；`—` 是「没查」，`0` 才是「查了、确实是零」）\n", unmeasured))
	}
	if grandTotal != nil && grandTotal.Tokens24h != listedTokens {
		md.WriteString("  ·  口径：全部数据源总量（与面板汇总栏同源）；下表逐条相加为 " + compact(listedTokens) + " tokens，差额来自离线但仍有用量记录、以及与宿主合并的内嵌组件\n")
	}
	md.WriteString("\n---\n\n")
	md.WriteString("## 1. 智能体健康与系统负载\n\n")
	md.WriteString("| 智能体 | 状态 | 进程 PID | CPU | 物理内存 | 健康评分 | 评级 | 诊断建议 |\n")
	md.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |\n")
	for _, snap := range snapshots {
		pid := "—"
		if snap.PID != nil {
			pid = fmt.Sprintf("%d", *snap.PID)
		}
		cpu := "—（本拍无差分窗口）"
		if snap.CPUPercent != nil {
			cpu = fmt.Sprintf("%.1f%%", *snap.CPUPercent)
		}
		memory := "—"
		if snap.MemoryBytes > 0 {
			memory = snap.MemoryText
		}
		suggestion := strings.ReplaceAll(strings.ReplaceAll(snap.Health.Suggestion, "|", "\\|"), "\n", " ")
		md.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s | %d | %s | %s |\n", cell(snap.Name), snap.LevelLabel+snap.ProvenanceSuffix, pid, cpu, memory, snap.Health.Score, snap.Health.GradeLabel, suggestion))
	}
	blind := []string{}
	for _, snap := range snapshots {
		if snap.Observability.Code != "blind_session_source" {
			continue
		}
		why := "有一条本机证据缺失"
		if len(snap.Observability.Evidence) > 0 {
			why = snap.Observability.Evidence[0]
		} else if snap.Observability.Summary != "" {
			why = snap.Observability.Summary
		}
		blind = append(blind, "- **"+cell(snap.Name)+"**："+why)
	}
	if len(blind) > 0 {
		md.WriteString("\n### 会话源不可读（下述智能体的「待机」只代表没有信号）\n\n")
		md.WriteString(strings.Join(blind, "\n") + "\n")
	}
	md.WriteString("\n")
	md.WriteString("## 2. Token 与成本消耗总览\n\n")
	md.WriteString("| 智能体 | 24h Token | 24h 成本 | 累计 Token | 累计成本 |\n")
	md.WriteString("| :--- | :--- | :--- | :--- | :--- |\n")
	for _, snap := range snapshots {
		if snap.TokenUsage == nil {
			md.WriteString("| " + cell(snap.Name) + " | — | — | — | — |\n")
			continue
		}
		usage := snap.TokenUsage
		md.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s |\n", cell(snap.Name), compact(usage.Tokens24h), costText(usage.Cost24h), compact(usage.TokensTotal), costText(usage.CostTotal)))
	}
	md.WriteString("\n")
	if len(history) > 0 {
		md.WriteString("## 3. 近期生命周期与告警事件流水\n\n")
		md.WriteString("| 时间 | 智能体 | 类型 | 耗时 | 摘要说明 |\n")
		md.WriteString("| :--- | :--- | :--- | :--- | :--- |\n")
		limit := len(history)
		if limit > 20 {
			limit = 20
		}
		for _, event := range history[:limit] {
			duration := "—"
			if event.Duration > 0 {
				duration = durationText(event.Duration)
			}
			md.WriteString(fmt.Sprintf("| %s | %s | %s | %s | %s |\n", timestampText(time.UnixMilli(event.Timestamp)), cell(event.AgentName), eventTypeText(event.EventType), duration, cell(eventSummary(event))))
		}
		md.WriteString("\n")
	}
	md.WriteString("> 本报告由 AgentIsland 自动生成并导出。\n")
	return Export{Filename: "AgentIsland_Audit_" + fileTimestamp(now) + ".md", Content: md.String()}
}

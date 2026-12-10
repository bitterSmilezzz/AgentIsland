package report

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"agentisland.local/core/cost"
	"agentisland.local/core/tokens"
)

type SourceUsage struct {
	AgentID     string
	Tokens      int64
	Cost        float64
	IsAvailable bool
}

type Timeline struct {
	Range   string
	Tokens  int64
	Cost    float64
	Sources []SourceUsage
	// Unaccounted counts sources that exist but could not be read. CONTEXT's
	// coverage rule requires the totals to say how many were left out: a source
	// nobody could read is not a source that spent zero.
	Unaccounted int
}

type Export struct {
	Filename string `json:"filename"`
	Content  string `json:"content"`
}

func durationMS(value string) int64 {
	switch value {
	case "week":
		return 7 * 24 * 3_600_000
	case "month":
		return 30 * 24 * 3_600_000
	default:
		return 24 * 3_600_000
	}
}

func rangeLabel(value string) string {
	switch value {
	case "week":
		return "最近 7 天 (7d)"
	case "month":
		return "最近 30 天 (30d)"
	default:
		return "最近 24 小时 (24h)"
	}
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

func timestampText(now time.Time) string {
	return fmt.Sprintf("%04d-%02d-%02d %02d:%02d:%02d", now.Year(), int(now.Month()), now.Day(), now.Hour(), now.Minute(), now.Second())
}

func fileTimestamp(now time.Time) string {
	return fmt.Sprintf("%04d%02d%02d_%02d%02d%02d", now.Year(), int(now.Month()), now.Day(), now.Hour(), now.Minute(), now.Second())
}

func escapeCSV(text string) string {
	guarded := text
	if len(text) > 0 {
		first := text[0]
		if first == '=' || first == '+' || first == '-' || first == '@' || first == '\t' || first == '\r' {
			guarded = "'" + text
		}
	}
	if strings.ContainsAny(guarded, ",\"\n") {
		return "\"" + strings.ReplaceAll(guarded, "\"", "\"\"") + "\""
	}
	return guarded
}

// BuildTimeline scans each configured agent root for the requested window.
func BuildTimeline(roots map[string][]string, rangeValue string, now time.Time) Timeline {
	return BuildTimelineSources(roots, nil, rangeValue, now)
}

// BuildTimelineSources includes declared SQLite ledgers alongside JSONL roots.
func BuildTimelineSources(roots map[string][]string, databases map[string]tokens.Database, rangeValue string, now time.Time) Timeline {
	duration := durationMS(rangeValue)
	timeline := Timeline{Range: rangeValue}
	agents := map[string]bool{}
	for agent := range roots {
		agents[agent] = true
	}
	for agent := range databases {
		agents[agent] = true
	}
	for agent := range agents {
		directories := roots[agent]
		available := false
		for _, directory := range directories {
			if info, err := os.Stat(directory); err == nil && info.IsDir() {
				available = true
			}
		}
		report := tokens.ScanRootsWindow(directories, now.UnixMilli(), duration)
		if database, ok := databases[agent]; ok {
			databaseReport, readable := tokens.ReadDatabaseWindow(database.Path, database.Schema, now.UnixMilli(), duration)
			available = available || readable
			report = tokens.MergeReports(report, databaseReport)
		}
		if report.Tokens24h == 0 && !available {
			// The source exists but nothing in it could be read. Keep the count so
			// the report can say so, instead of silently dropping the agent.
			timeline.Unaccounted++
			continue
		}
		timeline.Tokens += report.Tokens24h
		timeline.Cost += report.Cost24h
		timeline.Sources = append(timeline.Sources, SourceUsage{AgentID: agent, Tokens: report.Tokens24h, Cost: report.Cost24h, IsAvailable: available})
	}
	return timeline
}

func sortedSources(sources []SourceUsage) []SourceUsage {
	result := append([]SourceUsage(nil), sources...)
	sort.SliceStable(result, func(i, j int) bool { return result[i].Tokens > result[j].Tokens })
	return result
}

func Markdown(timeline Timeline, grandTokens int64, grandCostValue float64, now time.Time) Export {
	totalCost, costTextValue, estimated := cost.ResolveCost(timeline.Cost, nil, &timeline.Tokens)
	if costTextValue == "" {
		costTextValue = "$0.00"
	}
	estimatedText := ""
	if estimated {
		estimatedText = " (参考估算)"
	}
	var md strings.Builder
	md.WriteString("# AgentIsland Token 消费与用量分析报表\n")
	md.WriteString("- 导出时间：" + timestampText(now) + "\n")
	md.WriteString("- 统计周期：" + rangeLabel(timeline.Range) + "\n")
	md.WriteString(fmt.Sprintf("- 周期内 Token 消耗：**%s** (%d tokens)\n", compact(timeline.Tokens), timeline.Tokens))
	md.WriteString(fmt.Sprintf("- 周期内费用估算：**%s**%s\n", costTextValue, estimatedText))
	md.WriteString(fmt.Sprintf("- 累计历史总用量：%s (%s)\n", compact(grandTokens), cost.FormatCost(grandCostValue)))
	if timeline.Unaccounted > 0 {
		md.WriteString(fmt.Sprintf("- 本期未计入的来源：%d 个源没计入——它们存在但读不到，上面那几行的数字**不含它们的用量**\n", timeline.Unaccounted))
	}
	uncosted := []string{}
	for _, source := range timeline.Sources {
		model := source.AgentID
		if cost.IsUncosted(source.Cost, &model, source.Tokens) {
			uncosted = append(uncosted, source.AgentID)
		}
	}
	if len(uncosted) > 0 {
		md.WriteString(fmt.Sprintf("- 未计价来源：%d 个（%s）——有用量但费率表里没有对应模型，上面那几行的 `$0.00` **不代表免费**\n", len(uncosted), strings.Join(uncosted, "、")))
	}
	md.WriteString("\n\n---\n\n")
	md.WriteString("### 数据源与智能体分布\n\n")
	md.WriteString("| 智能体 (Agent) | Token 用量 | 预估/实际费用 | 状态 |\n")
	md.WriteString("| :--- | :--- | :--- | :--- |\n\n")
	for _, source := range sortedSources(timeline.Sources) {
		model := source.AgentID
		value, text, _ := cost.ResolveCost(source.Cost, &model, &source.Tokens)
		_ = value
		if text == "" {
			text = "$0.00"
		}
		status := "未发现"
		if source.IsAvailable {
			status = "已连接"
		}
		md.WriteString(fmt.Sprintf("| `%s` | %s | %s | %s |\n", source.AgentID, compact(source.Tokens), text, status))
	}
	md.WriteString("\n> 生成自 AgentIsland (macOS AI 智能体监控灵动岛)\n")
	_ = totalCost
	return Export{Filename: "AgentIsland_TokenReport_" + fileTimestamp(now) + ".md", Content: md.String()}
}

func CSV(timeline Timeline, now time.Time) Export {
	var csv strings.Builder
	csv.WriteString("\ufeff")
	csv.WriteString("报表时间,周期,Agent,Tokens,费用,状态\n")
	for _, source := range sortedSources(timeline.Sources) {
		model := source.AgentID
		_, text, _ := cost.ResolveCost(source.Cost, &model, &source.Tokens)
		if text == "" {
			text = "$0.00"
		}
		status := "未发现"
		if source.IsAvailable {
			status = "已连接"
		}
		csv.WriteString(fmt.Sprintf("%s,%s,%s,%d,%s,%s\n", escapeCSV(timestampText(now)), escapeCSV(rangeLabel(timeline.Range)), escapeCSV(source.AgentID), source.Tokens, escapeCSV(text), escapeCSV(status)))
	}
	if timeline.Unaccounted > 0 {
		// Keep the note in the status column. Empty usage fields distinguish it
		// from a measured source.
		note := fmt.Sprintf("本期未计入的来源：%d 个源没计入——它们存在但读不到", timeline.Unaccounted)
		fmt.Fprintf(&csv, "%s,%s,,,,%s\n", escapeCSV(timestampText(now)), escapeCSV(rangeLabel(timeline.Range)), escapeCSV(note))
	}
	return Export{Filename: "AgentIsland_TokenReport_" + fileTimestamp(now) + ".csv", Content: csv.String()}
}

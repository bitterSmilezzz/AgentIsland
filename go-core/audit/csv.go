package audit

import (
	"fmt"
	"strings"
	"time"
)

type Usage struct {
	Tokens24h     int64   `json:"tokens24h"`
	TokensTotal   int64   `json:"tokens_total"`
	Cost24h       float64 `json:"cost24h"`
	CostTotal     float64 `json:"cost_total"`
	CostEstimated bool    `json:"cost_estimated"`
}

type Observability struct {
	Code     string   `json:"code"`
	Summary  string   `json:"summary"`
	Evidence []string `json:"evidence"`
}

type Health struct {
	Score      int    `json:"score"`
	GradeLabel string `json:"gradeLabel"`
	Suggestion string `json:"suggestion"`
}

type Snapshot struct {
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	Level            string        `json:"level"`
	LevelLabel       string        `json:"level_label"`
	ProvenanceSuffix string        `json:"provenance_suffix"`
	MemoryText       string        `json:"memory_text"`
	PID              *int          `json:"pid"`
	CPUPercent       *float64      `json:"cpu_percent"`
	MemoryBytes      uint64        `json:"memory_bytes"`
	Health           Health        `json:"health"`
	TokenUsage       *Usage        `json:"token_usage"`
	Observability    Observability `json:"observability"`
}

type Export struct {
	Filename string `json:"filename"`
	Content  string `json:"content"`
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

// CSV mirrors the Rust audit report byte-for-byte, including the formula
// guard on text fields and empty strings for unmeasured values.
func CSV(snapshots []Snapshot, now time.Time) Export {
	var csv strings.Builder
	csv.WriteString("Timestamp,AgentID,AgentName,Level,PID,CPU_Percent,Memory_Bytes,HealthScore,Grade,Tokens_24h,Cost_24h,Tokens_Total,Cost_Total,Observability,ObservationEvidence\n")
	timeText := timestampText(now)
	for _, snap := range snapshots {
		pid := ""
		if snap.PID != nil {
			pid = fmt.Sprintf("%d", *snap.PID)
		}
		cpu := ""
		if snap.CPUPercent != nil {
			cpu = fmt.Sprintf("%.1f", *snap.CPUPercent)
		}
		diagnostic := ""
		if len(snap.Observability.Evidence) > 0 {
			diagnostic = snap.Observability.Evidence[0]
		}
		columns := []string{
			escapeCSV(timeText), escapeCSV(snap.ID), escapeCSV(snap.Name), escapeCSV(snap.Level), pid, cpu,
			fmt.Sprintf("%d", snap.MemoryBytes), fmt.Sprintf("%d", snap.Health.Score), escapeCSV(snap.Health.GradeLabel),
		}
		if snap.TokenUsage == nil {
			columns = append(columns, "", "", "", "")
		} else {
			usage := snap.TokenUsage
			columns = append(columns, fmt.Sprintf("%d", usage.Tokens24h), fmt.Sprintf("%.4f", usage.Cost24h), fmt.Sprintf("%d", usage.TokensTotal), fmt.Sprintf("%.4f", usage.CostTotal))
		}
		columns = append(columns, escapeCSV(snap.Observability.Code), escapeCSV(diagnostic))
		csv.WriteString(strings.Join(columns, ","))
		csv.WriteByte('\n')
	}
	return Export{Filename: "AgentIsland_Audit_" + fileTimestamp(now) + ".csv", Content: csv.String()}
}

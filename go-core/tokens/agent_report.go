package tokens

import (
	"sort"
	"time"
)

// AgentReport is the usage detail of one agent in the shape the analysis page
// expects: last-day totals, per-model rows, hourly buckets and the recorded
// conversation context. Usage is nil when no source could be measured.
type AgentReport struct {
	Context24h  ContextReport `json:"context24h"`
	Usage       *UsageSummary `json:"usage"`
	Models24h   []ModelUsage  `json:"models24h"`
	ModelsTotal []ModelUsage  `json:"models_total"`
	Hourly30d   [][2]int64    `json:"hourly30d"`
	Unaccounted int           `json:"unaccounted,omitempty"`
}

// UsageSummary is the aggregated usage of one agent.
type UsageSummary struct {
	Tokens24h     int64   `json:"tokens24h"`
	TokensTotal   int64   `json:"tokens_total"`
	Cost24h       float64 `json:"cost24h"`
	CostTotal     float64 `json:"cost_total"`
	CostEstimated bool    `json:"cost_estimated"`
}

// AgentSource locates one agent's usage sources.
type AgentSource struct {
	ID       string
	Name     string
	Roots    []string
	Database *Database
}

// BuildAgentReport scans the agent's sources and renders the report.
func BuildAgentReport(source AgentSource, now time.Time) AgentReport {
	nowMS, windowMS := now.UnixMilli(), WindowMS("month")
	collector := NewCollector(nowMS, windowMS)
	var rows []UsageLine
	readRoots := true
	ledgerReadable := false
	if db := source.Database; db != nil {
		rows, ledgerReadable = readDatabaseRows(db.Path, db.Schema)
		if db.replacesRollout() {
			readRoots = !ledgerReadable
		}
	}
	rootsReadable := readRoots && collector.AddRoots(source.Roots)
	if !rootsReadable && len(collector.Series().ModelsAll) > 0 {
		// Discard the incomplete JSONL batch before adding any measured ledger.
		collector = NewCollector(nowMS, windowMS)
	}
	collector.addDatabaseRows(rows)
	series := collector.Series()
	report := AgentReport{
		Models24h:   ModelList(series.Models24h),
		ModelsTotal: ModelList(series.ModelsAll),
		Hourly30d:   HourlyList(series.Hourly),
	}
	if ledgerReadable || rootsReadable {
		report.Usage = &UsageSummary{
			Tokens24h:     series.Tokens24h,
			TokensTotal:   series.TokensAll,
			Cost24h:       series.Cost24h,
			CostTotal:     series.CostAll,
			CostEstimated: series.CostEstimated(),
		}
	} else if len(source.Roots) > 0 || source.Database != nil {
		report.Unaccounted = 1
	}
	report.Context24h = BuildContextReport(source.ID, source.Name, series.Tokens24h, series.Context)
	return report
}

// CostEstimated reports whether any cost came from a rate-table estimate
// rather than from the source itself. A recorded cost stays unmarked.
func (s *Series) CostEstimated() bool {
	for _, model := range s.ModelsAll {
		if model.CostEstimated {
			return true
		}
	}
	return false
}

// MergeAgentReports aggregates the reports of several agents the way the
// analysis page's all-agents view expects.
func MergeAgentReports(reports []AgentReport) AgentReport {
	merged := AgentReport{Models24h: []ModelUsage{}, ModelsTotal: []ModelUsage{}, Hourly30d: [][2]int64{}}
	models24h := map[string]ModelUsage{}
	modelsTotal := map[string]ModelUsage{}
	hourly := map[int64]int64{}
	contexts := []ContextReport{}
	for _, report := range reports {
		merged.Unaccounted += report.Unaccounted
		if report.Usage == nil {
			continue
		}
		if merged.Usage == nil {
			merged.Usage = &UsageSummary{}
		}
		merged.Usage.Tokens24h += report.Usage.Tokens24h
		merged.Usage.TokensTotal += report.Usage.TokensTotal
		merged.Usage.Cost24h += report.Usage.Cost24h
		merged.Usage.CostTotal += report.Usage.CostTotal
		merged.Usage.CostEstimated = merged.Usage.CostEstimated || report.Usage.CostEstimated
		for _, model := range report.Models24h {
			entry := models24h[model.Model]
			entry.Model = model.Model
			entry.Tokens += model.Tokens
			entry.Cost += model.Cost
			entry.CostEstimated = entry.CostEstimated || model.CostEstimated
			models24h[model.Model] = entry
		}
		for _, model := range report.ModelsTotal {
			entry := modelsTotal[model.Model]
			entry.Model = model.Model
			entry.Tokens += model.Tokens
			entry.Cost += model.Cost
			entry.CostEstimated = entry.CostEstimated || model.CostEstimated
			modelsTotal[model.Model] = entry
		}
		for _, bucket := range report.Hourly30d {
			hourly[bucket[0]] += bucket[1]
		}
		contexts = append(contexts, report.Context24h)
	}
	merged.Models24h = ModelList(models24h)
	merged.ModelsTotal = ModelList(modelsTotal)
	buckets := make([][2]int64, 0, len(hourly))
	for bucket, tokens := range hourly {
		buckets = append(buckets, [2]int64{bucket, tokens})
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i][0] < buckets[j][0] })
	merged.Hourly30d = buckets
	merged.Context24h = MergeContextReports(contexts)
	return merged
}

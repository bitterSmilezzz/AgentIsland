package tokens

import (
	"sort"
)

// ContextKey identifies the recorded conversation context of a usage row. The
// provider and requested model come from the session records, never from the
// usage row itself.
type ContextKey struct {
	Provider       string
	RequestedModel string
}

// Series accumulates usage rows so one pass over the sources can answer every
// window question: the last 24 hours, the requested report window, the all-time
// totals and the hourly buckets.
type Series struct {
	Tokens24h int64
	Cost24h   float64
	Models24h map[string]ModelUsage
	TokensWin int64
	CostWin   float64
	ModelsWin map[string]ModelUsage
	TokensAll int64
	CostAll   float64
	ModelsAll map[string]ModelUsage
	Hourly    map[int64]int64
	Context   map[ContextKey]int64
}

// NewSeries returns an empty series ready to accumulate rows.
func NewSeries() *Series {
	return &Series{
		Models24h: map[string]ModelUsage{},
		ModelsWin: map[string]ModelUsage{},
		ModelsAll: map[string]ModelUsage{},
		Hourly:    map[int64]int64{},
		Context:   map[ContextKey]int64{},
	}
}

// Add records one usage row. cutoff24 bounds the last-day window and cutoffWin
// the report window; the hourly buckets follow the report window.
func (s *Series) Add(row UsageLine, cutoff24, cutoffWin int64) {
	if s.Models24h == nil {
		s.Models24h = map[string]ModelUsage{}
		s.ModelsWin = map[string]ModelUsage{}
		s.ModelsAll = map[string]ModelUsage{}
		s.Hourly = map[int64]int64{}
		s.Context = map[ContextKey]int64{}
	}
	s.TokensAll += row.Tokens
	s.CostAll += row.Cost
	s.addModel(s.ModelsAll, row)
	if row.TSMS >= cutoff24 {
		s.Tokens24h += row.Tokens
		s.Cost24h += row.Cost
		s.addModel(s.Models24h, row)
	}
	if row.TSMS < cutoffWin {
		return
	}
	s.TokensWin += row.Tokens
	s.CostWin += row.Cost
	s.addModel(s.ModelsWin, row)
	s.Hourly[row.TSMS-row.TSMS%3_600_000] += row.Tokens
	if row.Context != nil {
		s.Context[row.Context.Key()] += row.Tokens
	}
}

func (s *Series) addModel(models map[string]ModelUsage, row UsageLine) {
	entry := models[row.Model]
	entry.Model = row.Model
	entry.Tokens += row.Tokens
	entry.Cost += row.Cost
	if row.Cost > 0 && row.CostEstimated {
		entry.CostEstimated = true
	}
	models[row.Model] = entry
}

// ModelList returns model rows ordered by tokens.
func ModelList(models map[string]ModelUsage) []ModelUsage {
	list := make([]ModelUsage, 0, len(models))
	for _, model := range models {
		list = append(list, model)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Tokens > list[j].Tokens })
	return list
}

// HourlyList returns the hourly buckets ordered by their start timestamp.
func HourlyList(hourly map[int64]int64) [][2]int64 {
	list := make([][2]int64, 0, len(hourly))
	for bucket, tokens := range hourly {
		list = append(list, [2]int64{bucket, tokens})
	}
	sort.Slice(list, func(i, j int) bool { return list[i][0] < list[j][0] })
	return list
}

// Cutoff returns the start of the requested window.
func Cutoff(nowMS, windowMS int64) int64 {
	return nowMS - windowMS
}

// WindowMS returns the millisecond length of a report range.
func WindowMS(rangeValue string) int64 {
	switch rangeValue {
	case "week":
		return 7 * 24 * 3_600_000
	case "month":
		return 30 * 24 * 3_600_000
	default:
		return 24 * 3_600_000
	}
}

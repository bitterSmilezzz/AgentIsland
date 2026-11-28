package duration

import "fmt"

const (
	MaxRecordsPerAgent = 100
	DefaultWindowMS    = 24 * 3600 * 1000
	MinTaskSeconds     = 3.5
)

type Stats struct {
	TotalWorkTime      float64 `json:"totalWorkTime"`
	TaskCount          int     `json:"taskCount"`
	AverageDuration    float64 `json:"averageDuration"`
	MaxDuration        float64 `json:"maxDuration"`
	FormattedTotalTime string  `json:"formattedTotalTime"`
	FormattedAverage   string  `json:"formattedAverageDuration"`
}

func emptyStats() Stats {
	stats := Stats{}
	stats.refresh()
	return stats
}

func (s *Stats) refresh() {
	s.FormattedTotalTime = FormattedTotal(s.TotalWorkTime)
	s.FormattedAverage = FormattedAverage(s.AverageDuration)
}

func FormattedTotal(seconds float64) string {
	if seconds <= 0 {
		return "0秒"
	}
	total := int64(seconds + 0.5)
	if total < 60 {
		return fmt.Sprintf("%d秒", total)
	}
	if total < 3600 {
		minutes, secs := total/60, total%60
		if secs > 0 {
			return fmt.Sprintf("%d分%d秒", minutes, secs)
		}
		return fmt.Sprintf("%d分钟", minutes)
	}
	hours, minutes := total/3600, (total%3600)/60
	if minutes > 0 {
		return fmt.Sprintf("%d小时%d分", hours, minutes)
	}
	return fmt.Sprintf("%d小时", hours)
}

func FormattedAverage(seconds float64) string {
	if seconds <= 0 {
		return "—"
	}
	total := int64(seconds + 0.5)
	if total < 60 {
		return fmt.Sprintf("%d秒/次", total)
	}
	minutes, secs := total/60, total%60
	if secs > 0 {
		return fmt.Sprintf("%d分%d秒/次", minutes, secs)
	}
	return fmt.Sprintf("%d分/次", minutes)
}

type record struct {
	duration  float64
	timestamp int64
}

type Tracker struct {
	records map[string][]record
}

func NewTracker() *Tracker { return &Tracker{records: map[string][]record{}} }

func (t *Tracker) Record(agentID string, seconds float64, timestamp int64) {
	if seconds <= 0 {
		return
	}
	list := t.records[agentID]
	list = append(list, record{duration: seconds, timestamp: timestamp})
	if len(list) > MaxRecordsPerAgent {
		list = list[len(list)-MaxRecordsPerAgent:]
	}
	t.records[agentID] = list
}

func (t *Tracker) Stats(agentID string, windowMS, now int64) Stats {
	list, ok := t.records[agentID]
	if !ok {
		return emptyStats()
	}
	stats := emptyStats()
	for _, item := range list {
		if now-item.timestamp <= windowMS {
			stats.TotalWorkTime += item.duration
			stats.TaskCount++
			if item.duration > stats.MaxDuration {
				stats.MaxDuration = item.duration
			}
		}
	}
	if stats.TaskCount > 0 {
		stats.AverageDuration = stats.TotalWorkTime / float64(stats.TaskCount)
	}
	stats.refresh()
	return stats
}

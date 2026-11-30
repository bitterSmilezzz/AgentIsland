package remote

import (
	"fmt"
	"sort"
	"sync"
)

const (
	MaxLatencySamples    = 1000
	TargetP95MS          = 1000
	MinSamplesForVerdict = 20
)

type LatencySummary struct {
	Samples          int    `json:"samples"`
	P95MS            *int64 `json:"p95Ms"`
	Discarded        uint64 `json:"discarded"`
	VerdictAvailable bool   `json:"verdictAvailable"`
	MeetsTarget      *bool  `json:"meetsTarget"`
}

// Latency keeps the last 1000 non-negative elapsed samples.
type Latency struct {
	mu        sync.Mutex
	samples   []int64
	discarded uint64
}

func (l *Latency) Record(elapsedMS int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if elapsedMS < 0 {
		l.discarded++
		return false
	}
	if len(l.samples) == MaxLatencySamples {
		l.samples = l.samples[1:]
	}
	l.samples = append(l.samples, elapsedMS)
	return true
}

func (l *Latency) Summary() LatencySummary {
	l.mu.Lock()
	samples := len(l.samples)
	discarded := l.discarded
	var percentile *int64
	if samples > 0 {
		sorted := append([]int64{}, l.samples...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		rank := (95*samples + 99) / 100
		index := rank - 1
		if index < 0 {
			index = 0
		}
		if index >= samples {
			index = samples - 1
		}
		value := sorted[index]
		percentile = &value
	}
	l.mu.Unlock()
	summary := LatencySummary{Samples: samples, Discarded: discarded, P95MS: percentile, VerdictAvailable: samples >= MinSamplesForVerdict && discarded == 0}
	if summary.VerdictAvailable && summary.P95MS != nil {
		meets := *summary.P95MS <= TargetP95MS
		summary.MeetsTarget = &meets
	}
	return summary
}

func (l *Latency) ReportLine() string {
	summary := l.Summary()
	measurement := "尚无样本"
	if summary.P95MS != nil {
		measurement = fmt.Sprintf("p95 %dms", *summary.P95MS)
	}
	verdict := fmt.Sprintf("样本不足 %d，未判定", MinSamplesForVerdict)
	if summary.MeetsTarget != nil {
		if *summary.MeetsTarget {
			verdict = fmt.Sprintf("≤ %dms，达标", TargetP95MS)
		} else {
			verdict = fmt.Sprintf("> %dms，未达标", TargetP95MS)
		}
	} else if summary.Discarded > 0 {
		verdict = "测量不完整，未判定"
	}
	return fmt.Sprintf("入队延迟 %s（样本 %d，丢弃 %d，%s）", measurement, summary.Samples, summary.Discarded, verdict)
}

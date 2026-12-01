package engine

import "time"

// MemoryGrowthEvidence is the structured verdict of the sustained memory
// growth window. The UI and the notifier read this instead of matching wording
// in a free-form issue string: a string match silently stops working the day
// somebody rewords the message, and that is exactly how the previous build
// shipped an unreachable branch.
//
// Growth is a *trend* reading, never a leak diagnosis. See CONTEXT 的
// 「内存增长观测（Memory growth）」: steady high RSS is not an anomaly, and
// growth only asks the operator to look, not to restart.
type MemoryGrowthEvidence struct {
	Kind string `json:"kind"`
	// Growing is true only when the window holds the two sustained increases.
	Growing bool `json:"growing"`
	// WindowSeconds is how much observation the verdict rests on.
	WindowSeconds float64 `json:"windowSeconds"`
	// DeltaBytes is the growth across the compared windows.
	DeltaBytes uint64 `json:"deltaBytes"`
	// CurrentBytes is the latest RSS reading.
	CurrentBytes uint64 `json:"currentBytes"`
	// Text is the operator-facing sentence. It always states duration, growth
	// and the current reading, and never claims a leak.
	Text string `json:"text"`
}

// MemoryGrowthKind names this evidence family on the wire.
const MemoryGrowthKind = "memory_growth"

// Growth window limits. They are constants because they are the rule, not a
// tuning knob: RSS must be at least this large, two consecutive windows must
// each grow by at least this much and this proportion, and a drop larger than
// this is a wobble rather than growth.
const (
	growthFloorBytes    = 2 << 30 // 2 GiB
	growthWindow        = 5 * time.Minute
	growthMinDeltaBytes = 512 << 20 // 512 MiB
	growthMinRatio      = 0.25
	growthMaxDropRatio  = 0.05
	// growthMaxGap discards a baseline when sampling stopped for longer than
	// this: an unobserved interval cannot be called growth.
	growthMaxGap = 30 * time.Second
	// growthMaxSamples bounds the retained series (CONTEXT: 窗口上限 1280 条).
	growthMaxSamples = 1280
)

type growthSample struct {
	at  time.Time
	pid int
	rss uint64
}

// MemoryGrowthWindow is a bounded series of RSS readings for one process.
//
// It is deliberately not a "high RSS" detector: a stable plateau is normal for
// desktop agents, and the previous rule that scored 2 GiB as a leak is what
// ADR 0019 exists to undo.
type MemoryGrowthWindow struct {
	samples []growthSample
}

// Observe records one reading and returns the verdict after folding it in.
//
// Every refusal to conclude is expressed by returning Growing=false with the
// observation it actually has. A discarded baseline starts a new window, so an
// unobserved interval is never reported as growth.
func (w *MemoryGrowthWindow) Observe(pid int, rss uint64, now time.Time) MemoryGrowthEvidence {
	if len(w.samples) > 0 {
		last := w.samples[len(w.samples)-1]
		// A pid change, a clock going backwards or a sampling gap all mean the
		// old baseline describes a different observation; discard it.
		if last.pid != pid || now.Before(last.at) || now.Sub(last.at) > growthMaxGap {
			w.samples = nil
		}
	}
	w.samples = append(w.samples, growthSample{at: now, pid: pid, rss: rss})
	if len(w.samples) > growthMaxSamples {
		w.samples = w.samples[len(w.samples)-growthMaxSamples:]
	}
	// Evaluate against the latest recorded instant, not the caller's argument:
	// after a discard the appended sample is the only anchor that describes the
	// window we are actually reporting on.
	return w.evaluate(rss)
}

// evaluate compares the current reading with the one about one window earlier.
func (w *MemoryGrowthWindow) evaluate(rss uint64) MemoryGrowthEvidence {
	evidence := MemoryGrowthEvidence{Kind: MemoryGrowthKind, CurrentBytes: rss}
	if len(w.samples) == 0 {
		return evidence
	}
	now := w.samples[len(w.samples)-1].at
	// The window is only usable when it actually spans the comparison period.
	oldest := w.samples[0]
	evidence.WindowSeconds = now.Sub(oldest.at).Seconds()
	if rss < growthFloorBytes {
		// Below the floor there is no claim to make at all.
		return evidence
	}
	// Pick the newest sample that is at least one window older than the latest.
	var prior *growthSample
	for index := len(w.samples) - 2; index >= 0; index-- {
		if now.Sub(w.samples[index].at) >= growthWindow {
			prior = &w.samples[index]
			break
		}
	}
	if prior == nil {
		// Not enough history yet: a single reading is not a trend.
		return evidence
	}
	if prior.rss == 0 {
		return evidence
	}
	if rss <= prior.rss {
		return evidence
	}
	delta := rss - prior.rss
	ratio := float64(delta) / float64(prior.rss)
	if delta < growthMinDeltaBytes || ratio < growthMinRatio {
		return evidence
	}
	// A fall larger than the tolerance inside the compared stretch says the
	// series wobbled rather than grew.
	//
	// This must be measured against a running peak, not against the latest
	// value: during real growth every earlier sample is "lower than current",
	// so comparing to the latest would reject every genuine increase.
	// The peak starts at the baseline and advances sample by sample; seeding it
	// with the latest value would make every earlier sample look like a fall.
	peak := prior.rss
	for _, sample := range w.samples {
		if !sample.at.After(prior.at) {
			continue
		}
		if sample.rss > peak {
			peak = sample.rss
		}
		if peak == 0 {
			continue
		}
		if drop := float64(peak-sample.rss) / float64(peak); drop > growthMaxDropRatio {
			return evidence
		}
	}
	evidence.DeltaBytes = delta
	evidence.Growing = true
	evidence.Text = growthText(evidence)
	return evidence
}

func formatSeconds(value float64) string {
	minutes := int(value / 60)
	seconds := int(value) % 60
	if minutes > 0 {
		return formatInt(int64(minutes)) + " 分钟 " + formatInt(int64(seconds)) + " 秒"
	}
	return formatInt(int64(seconds)) + " 秒"
}

func formatBytes(bytes uint64) string {
	if bytes >= 1<<30 {
		return formatFloat(float64(bytes)/float64(1<<30)) + " GiB"
	}
	if bytes >= 1<<20 {
		return formatFloat(float64(bytes)/float64(1<<20)) + " MiB"
	}
	return formatInt(int64(bytes/1024)) + " KiB"
}

func growthText(e MemoryGrowthEvidence) string {
	return formatSeconds(e.WindowSeconds) + " 内增长 " + formatBytes(e.DeltaBytes) +
		"，当前占用 " + formatBytes(e.CurrentBytes) +
		"。这是资源趋势提醒，不证明泄漏；请结合任务进展与系统内存压力判断"
}

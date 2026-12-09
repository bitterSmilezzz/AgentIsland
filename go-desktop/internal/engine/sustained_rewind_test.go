package engine

import (
	"testing"
	"time"
)

// 归档 Rust 有一条用例 clock_rewind_reanchors_hold_without_perpetually_renewing_it：
// 时钟往回跳之后 hold 必须重新锚定，而不是按旧锚点继续算、也不是无限续期。
// Go 的 SustainedObservation 用 now.Sub(last) > duration 判「间隔太长就重开窗口」，
// 而这个比较只在时间往前时成立——回拨时差值为负，于是旧锚点被保留下来。
//
// 后果是具体的：卡死判据会按一个在未来的锚点算 elapsed，可能立刻报「卡死」，
// 或者把回拨前的高 CPU 与回拨后的读数拼成一段。
func TestSustainedObservationReanchorsWhenTheClockGoesBackwards(t *testing.T) {
	var observation SustainedObservation
	duration := 10 * time.Second
	start := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	// 先在 start 处记一次高 CPU：highSince = start。
	observation.Observe(start, 95.0, 70.0, duration)

	// 时钟回拨到 start 之前 5 秒：这是一次倒退，不是「过了很久」。
	rewound := start.Add(-5 * time.Second)
	observation.Observe(rewound, 95.0, 70.0, duration)

	// 回拨当场必须沉默：窗口刚重新锚定，一个 duration 还没攒够。
	// 这一格抓的是「旧锚点被保留」——那样 elapsed 会立刻超过一个窗口。
	if verdict := observation.Verdict(rewound, duration); verdict != nil {
		t.Fatalf("a regained window must not answer yet: %v", *verdict)
	}

	// 从回拨点起算满一个 duration 之后才成立。
	if verdict := observation.Verdict(rewound.Add(duration), duration); verdict == nil || !*verdict {
		t.Fatalf("once the rewound window elapses the verdict must hold: %v", verdict)
	}
}

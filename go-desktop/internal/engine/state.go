package engine

import (
	"fmt"
	"math"
	"time"

	"agentisland.local/core/agents"
)

func latency() map[string]any {
	return map[string]any{"samples": 0, "p95Ms": nil, "discarded": 0, "verdictAvailable": false, "meetsTarget": nil}
}

func persistence() map[string]any {
	return map[string]any{"enabled": false, "healthy": false, "pending": false, "saved": false, "blocked": false, "error": nil, "generation": 0, "attempted_generation": 0, "saved_generation": 0, "failures": 0}
}

// Level applies the settings CPU threshold with the profile floor only able to
// raise it, mirroring the Rust decision direction.
func Level(cpu float64, floor *float64, threshold float64) (string, string) {
	effective := threshold
	if floor != nil && *floor > effective {
		effective = *floor
	}
	if cpu >= effective {
		return "working", "工作中"
	}
	return "idle", "空闲"
}

func memoryText(bytes uint64) string {
	if bytes >= 1<<30 {
		return formatFloat(float64(bytes)/float64(1<<30)) + "G"
	}
	if bytes >= 1<<20 {
		return formatFloat(float64(bytes)/float64(1<<20)) + "M"
	}
	return formatFloat(float64(bytes)/1024) + "K"
}

func formatFloat(value float64) string {
	rounded := math.Round(value)
	if math.Abs(value-rounded) < 0.05 {
		return trimZero(rounded)
	}
	return trimZero(math.Round(value*10) / 10)
}

func trimZero(value float64) string {
	text := ""
	if value == math.Trunc(value) {
		text = formatInt(int64(value))
	} else {
		text = formatOneDecimal(value)
	}
	return text
}

func formatInt(value int64) string {
	if value == 0 {
		return "0"
	}
	negative := value < 0
	if negative {
		value = -value
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	if negative {
		return "-" + string(digits)
	}
	return string(digits)
}

func formatOneDecimal(value float64) string {
	whole := int64(value)
	tenths := int64(math.Round((value - float64(whole)) * 10))
	if tenths >= 10 {
		whole++
		tenths = 0
	}
	if tenths < 0 {
		tenths = 0
	}
	return formatInt(whole) + "." + formatInt(tenths)
}

// Snapshot builds the honest subset this migration can sample: running
// process identity, CPU and memory. Session/token signals stay nil.
func MakeSnapshot(profile agents.AgentProfile, glyph, emoji string, floor *float64, threshold float64, pid int, cpu float64, memoryBytes uint64, isHung *bool, usage *TokenUsage) Snapshot {
	level, label := Level(cpu, floor, threshold)
	installed := true
	observed := Observability{Code: "observed", Summary: "仅进程与资源", Evidence: []string{"本轮只读到了进程采样"}}
	levelCPU := cpu
	health := EvaluateHealth(true, isHung, &levelCPU, memoryText(memoryBytes))
	stats := WorkStats{FormattedTotalTime: "0秒", FormattedAverage: "—"}
	return Snapshot{
		ID: profile.ID, Name: profile.Name, Glyph: glyph, Emoji: emoji,
		Level: level, LevelLabel: label, Observability: observed, IsHung: isHung, Health: health,
		ProcessRunning: true, Installed: &installed, CPUPercent: cpu, WorkStats: stats,
		MemoryBytes: memoryBytes, MemoryText: memoryText(memoryBytes), LastActivityText: "—",
		PID: &pid, CurrentAction: "", BackgroundTasks: []any{}, Subagents: []any{}, TokenUsage: usage,
	}
}

// TimeAgoText mirrors filemon::time_ago_text; nil means "no signal", not 0s.
func TimeAgoText(seconds *float64) string {
	if seconds == nil {
		return "—"
	}
	value := *seconds
	if value < 0 {
		value = 0
	}
	rounded := int64(math.Round(value))
	switch {
	case rounded < 5:
		return "刚刚"
	case rounded < 60:
		return fmt.Sprintf("%ds 前", rounded)
	case rounded < 3600:
		return fmt.Sprintf("%dm 前", rounded/60)
	default:
		return fmt.Sprintf("%dh 前", rounded/3600)
	}
}

// DecideLevel mirrors the Rust activity decision for the signals this build has.
func DecideLevel(running bool, cpu *float64, lastWriteAgo *float64, workingWindow, threshold float64) string {
	if !running {
		return "offline"
	}
	if lastWriteAgo != nil && *lastWriteAgo >= 0 && *lastWriteAgo <= workingWindow {
		return "working"
	}
	if cpu != nil && *cpu >= threshold {
		return "working"
	}
	return "idle"
}

// MakeOffline mirrors the Rust engine entry for a tool with no matching process.
// Installed stays nil because nothing was scanned in this build: unknown is not
// the same as "not installed".
func MakeOffline(profile agents.AgentProfile, installed *bool) Snapshot {
	return Snapshot{
		ID: profile.ID, Name: profile.Name, Glyph: profile.Glyph, Emoji: profile.Emoji,
		Level: "offline", LevelLabel: "离线", ProcessRunning: false, Installed: installed,
		CPUPercent: 0, MemoryBytes: 0, MemoryText: "—",
		Health: EvaluateHealth(false, nil, nil, "—"), Observability: Observability{Code: "not_running", Summary: "未运行"},
	}
}

func BuildState(snapshots []Snapshot, edge, shell, sidebarEdge, appearance string) State {
	working := false
	attention := false
	grandTotal := &TokenUsage{}
	measured := true
	for index := range snapshots {
		usage := snapshots[index].TokenUsage
		if usage == nil {
			if snapshots[index].ProcessRunning {
				measured = false
			}
			continue
		}
		grandTotal.Tokens24h += usage.Tokens24h
		grandTotal.TokensTotal += usage.TokensTotal
		grandTotal.Cost24h += usage.Cost24h
		grandTotal.CostTotal += usage.CostTotal
		grandTotal.CostEstimated = grandTotal.CostEstimated || usage.CostEstimated
	}
	var total *TokenUsage
	if measured {
		total = grandTotal
	}
	for _, snap := range snapshots {
		if snap.Level == "working" {
			working = true
		}
		if snap.Level == "attention" {
			attention = true
		}
	}
	return State{
		Snapshots: snapshots, GrandTotal: total,
		LatestEvent: nil, SessionNavigation: map[string]any{}, EventNavigation: map[string]any{},
		PendingEvents: 0, RecentOutbound: []any{},
		DockEdge: edge, ShellMode: shell, SidebarEdge: sidebarEdge, SidebarWidth: 320,
		Appearance: appearance, AnyWorking: working, HasAttention: attention, Demo: false,
		NotifyLatency: latency(), NotifyOutbound: latency(), NotifyPersistence: persistence(),
	}
}

var _ = time.Now

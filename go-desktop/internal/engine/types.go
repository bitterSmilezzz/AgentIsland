package engine

type TokenUsage struct {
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
	Score      int      `json:"score"`
	Grade      string   `json:"grade"`
	GradeLabel string   `json:"gradeLabel"`
	Summary    string   `json:"summary"`
	Issues     []string `json:"issues"`
	Suggestion string   `json:"suggestion"`
}

type WorkStats struct {
	TotalWorkTime      float64 `json:"totalWorkTime"`
	TaskCount          int64   `json:"taskCount"`
	AverageDuration    float64 `json:"averageDuration"`
	MaxDuration        float64 `json:"maxDuration"`
	FormattedTotalTime string  `json:"formattedTotalTime"`
	FormattedAverage   string  `json:"formattedAverageDuration"`
}

type Snapshot struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	Glyph         string        `json:"glyph"`
	Emoji         string        `json:"emoji"`
	Level         string        `json:"level"`
	LevelLabel    string        `json:"level_label"`
	Observability Observability `json:"observability"`
	IsHung        *bool         `json:"is_hung"`
	// MemoryGrowth carries the structured sustained-growth verdict. The UI reads
	// this instead of matching wording in Issues: a string match stops working
	// silently the day somebody rewords the text.
	MemoryGrowth       *MemoryGrowthEvidence `json:"memory_growth,omitempty"`
	Health             Health                `json:"health"`
	ProcessRunning     bool                  `json:"process_running"`
	Installed          *bool                 `json:"installed"`
	CPUPercent         float64               `json:"cpu_percent"`
	WorkStats          WorkStats             `json:"work_stats"`
	Provenance         *string               `json:"provenance"`
	ProvenanceSuffix   string                `json:"provenance_suffix"`
	MemoryBytes        uint64                `json:"memory_bytes"`
	MemoryText         string                `json:"memory_text"`
	LastActivityText   string                `json:"last_activity_text"`
	TokenUsage         *TokenUsage           `json:"token_usage"`
	PID                *int                  `json:"pid"`
	CurrentAction      string                `json:"current_action"`
	SubagentCount      int                   `json:"subagent_count"`
	SessionProbeHealth any                   `json:"session_probe_health"`
	BackgroundTasks    []any                 `json:"background_tasks"`
	Subagents          []any                 `json:"subagents"`
	TokenBreakdown     any                   `json:"token_breakdown"`
}

type State struct {
	Snapshots []Snapshot `json:"snapshots"`
	// GrandTotal is nil when any running tool has no usage reading: a partial
	// sum would read as a complete one for the whole machine.
	GrandTotal        *TokenUsage `json:"grand_total"`
	LatestEvent       any         `json:"latest_event"`
	SessionNavigation any         `json:"session_navigation"`
	EventNavigation   any         `json:"event_navigation"`
	PendingEvents     int         `json:"pending_events"`
	RecentOutbound    []any       `json:"recent_outbound"`
	DockEdge          string      `json:"dock_edge"`
	ShellMode         string      `json:"shell_mode"`
	SidebarEdge       string      `json:"sidebar_edge"`
	SidebarWidth      float64     `json:"sidebar_width"`
	Appearance        string      `json:"appearance"`
	AnyWorking        bool        `json:"any_working"`
	HasAttention      bool        `json:"has_attention"`
	Demo              bool        `json:"demo"`
	NotifyLatency     any         `json:"notify_latency"`
	NotifyOutbound    any         `json:"notify_outbound_latency"`
	NotifyPersistence any         `json:"notify_persistence"`
	NotifyUnacked     int         `json:"notify_unacked"`
	NotifyDuplicates  int64       `json:"notify_duplicates"`
	NotifyConflicts   int64       `json:"notify_conflicts"`
	NotifyEvicted     int64       `json:"notify_evicted"`
	NotifyRestored    int64       `json:"notify_restored"`
}

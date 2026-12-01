// Package settings is the Go port of the Rust settings store.
package settings

import (
	"math"
	"sort"
	"strings"

	"strconv"

	"agentisland.local/core/placement"
)

const (
	defaultSidebar  = placement.DefaultSidebarWidth
	runawayCPU      = 70.0
	runawayDuration = 300.0
)

type Policy struct {
	MasterEnabled   bool   `json:"masterEnabled"`
	SendCompleted   bool   `json:"sendCompleted"`
	SendAttention   bool   `json:"sendAttention"`
	SendCostSpike   bool   `json:"sendCostSpike"`
	SendQuestion    bool   `json:"sendQuestion"`
	SendFailure     bool   `json:"sendFailure"`
	SendReview      bool   `json:"sendReview"`
	SendSchedule    bool   `json:"sendSchedule"`
	SendChief       bool   `json:"sendChief"`
	ThrottleSeconds int64  `json:"throttleSeconds"`
	QuietStart      string `json:"quietStart"`
	QuietEnd        string `json:"quietEnd"`
	OnlyWhenAway    bool   `json:"onlyWhenAway"`
	AwayIdleSeconds int64  `json:"awayIdleSeconds"`
}

type ChannelConfig struct {
	TopicOrURL          string
	URLTemplate         string
	BodyTemplate        string
	UseJSONBody         bool
	SMTPHost            string
	SMTPPort            int64
	SMTPUser            string
	SMTPTo              string
	IncludeActionDetail bool
}

type Settings struct {
	Appearance               string
	ShellMode                string
	SidebarEdge              string
	SidebarWidth             float64
	DockEdge                 string
	DockAnchor               float64
	CollapseDelay            float64
	SampleInterval           float64
	IdleSampleInterval       float64
	WorkingWindow            float64
	MinWorkingHold           float64
	ActiveSessionWindow      float64
	RunawayCPUAlert          bool
	RunawayCPUThreshold      float64
	RunawayDurationThreshold float64
	CPUThreshold             float64
	BatterySaverEnabled      bool
	TokenAlertEnabled        bool
	AutoAnomaliesAlert       bool
	RemoteKind               string
	RemotePolicy             Policy
	RemoteChannels           map[string]ChannelConfig
	TokenAlertThreshold      int64
	DailyTokenBudget         int64
	OTLPEnabled              bool
	// GatewayStateDir is the directory the operator passed to "gateway serve
	// --state-dir". The desktop cannot discover it: the flag lives on a command
	// line in another process. Empty means no gateway is connected, which the
	// UI must show as "not connected" rather than as zero spend.
	GatewayStateDir      string
	// GatewayConfigPath is gateway config.yaml paired with the state dir for billing.
	GatewayConfigPath    string
	OTLPEndpoint         string
	OTLPInterval         float64
	ToolTokenBudgets     map[string]int64
	BudgetAlertEnabled   bool
	NotificationPolicy   string
	PlayCompletionSound  bool
	DisabledAgents       []string
	LaunchAtLogin        bool
	HideDockedSliver     bool
	CompactView          bool
	GlobalHotKeyEnabled  bool
	MenuBarBadgeMode     string
	ScreenFollowMode     string
	SkippedUpdateVersion *string
}

func Default() Settings {
	return Settings{
		Appearance: "system", ShellMode: "island", SidebarEdge: "right", SidebarWidth: defaultSidebar,
		DockEdge: "top", DockAnchor: 0.5, CollapseDelay: 0.5, SampleInterval: 2.0,
		IdleSampleInterval: 5.0, WorkingWindow: 60.0, MinWorkingHold: 10.0,
		ActiveSessionWindow: 600.0, RunawayCPUAlert: true, RunawayCPUThreshold: runawayCPU,
		RunawayDurationThreshold: runawayDuration, CPUThreshold: 6.0, BatterySaverEnabled: true,
		TokenAlertEnabled: true, AutoAnomaliesAlert: true, RemoteKind: "ntfy",
		RemotePolicy: Policy{
			SendCompleted: true, SendAttention: true, SendCostSpike: true, SendQuestion: true,
			SendFailure: true, SendReview: true, SendSchedule: true, SendChief: true,
			ThrottleSeconds: 90, AwayIdleSeconds: 120,
		},
		RemoteChannels: map[string]ChannelConfig{}, TokenAlertThreshold: 200_000,
		OTLPInterval: 300.0, ToolTokenBudgets: map[string]int64{}, BudgetAlertEnabled: true,
		NotificationPolicy: "standard", PlayCompletionSound: true,
		DisabledAgents: []string{"continue"}, GlobalHotKeyEnabled: true,
		MenuBarBadgeMode: "iconOnly", ScreenFollowMode: "followMouse",
	}
}

// Normalized applies the same clamps as the Rust reader, in the same order:
// NaN first, then ranges, then the dependent pair.
func (s Settings) Normalized() Settings {
	base := Default()
	for _, pair := range []struct {
		value    *float64
		fallback float64
	}{
		{&s.SampleInterval, base.SampleInterval}, {&s.IdleSampleInterval, base.IdleSampleInterval},
		{&s.WorkingWindow, base.WorkingWindow}, {&s.CPUThreshold, base.CPUThreshold},
		{&s.ActiveSessionWindow, base.ActiveSessionWindow}, {&s.MinWorkingHold, base.MinWorkingHold},
		{&s.RunawayCPUThreshold, base.RunawayCPUThreshold}, {&s.OTLPInterval, base.OTLPInterval},
		{&s.RunawayDurationThreshold, base.RunawayDurationThreshold},
	} {
		if math.IsNaN(*pair.value) {
			*pair.value = pair.fallback
		}
	}
	for i, id := range s.DisabledAgents {
		switch id {
		case "roo":
			s.DisabledAgents[i] = "roo-code"
		case "chatgpt":
			s.DisabledAgents[i] = "codex"
		}
	}
	seen := map[string]bool{}
	kept := make([]string, 0, len(s.DisabledAgents))
	for _, id := range s.DisabledAgents {
		if id == "ego-browser" || seen[id] {
			continue
		}
		seen[id] = true
		kept = append(kept, id)
	}
	s.DisabledAgents = kept
	clamp := func(v, lo, hi float64) float64 { return math.Min(math.Max(v, lo), hi) }
	s.CPUThreshold = clamp(s.CPUThreshold, 1, 50)
	s.SampleInterval = clamp(s.SampleInterval, 0.5, 600)
	s.IdleSampleInterval = clamp(s.IdleSampleInterval, 0.5, 600)
	s.WorkingWindow = clamp(s.WorkingWindow, 10, 300)
	s.ActiveSessionWindow = clamp(s.ActiveSessionWindow, 60, 3600)
	s.MinWorkingHold = clamp(s.MinWorkingHold, 1, 300)
	s.RunawayCPUThreshold = clamp(s.RunawayCPUThreshold, 10, 100)
	s.RunawayDurationThreshold = clamp(s.RunawayDurationThreshold, 30, 3600)
	s.OTLPInterval = clamp(s.OTLPInterval, 30, 3600)
	s.OTLPEndpoint = strings.TrimSpace(s.OTLPEndpoint)
	s.CollapseDelay = clamp(s.CollapseDelay, 0.2, 5)
	if s.SampleInterval > s.IdleSampleInterval {
		s.SampleInterval = s.IdleSampleInterval
	}
	s.TokenAlertThreshold = clampInt(s.TokenAlertThreshold, 1_000, 10_000_000)
	s.DailyTokenBudget = clampInt(s.DailyTokenBudget, 0, 1_000_000_000)
	budgets := make(map[string]int64, len(s.ToolTokenBudgets))
	keys := make([]string, 0, len(s.ToolTokenBudgets))
	for id := range s.ToolTokenBudgets {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		value := s.ToolTokenBudgets[id]
		if id == "" || len(id) > 64 || value <= 0 || !safeID(id) {
			continue
		}
		if len(budgets) == 128 {
			break
		}
		budgets[id] = min(value, 1_000_000_000)
	}
	s.ToolTokenBudgets = budgets
	s.DockAnchor = clamp(s.DockAnchor, 0, 1)
	switch s.MenuBarBadgeMode {
	case "iconOnly", "activeCount", "tokenUsage":
	default:
		s.MenuBarBadgeMode = "iconOnly"
	}
	switch s.ScreenFollowMode {
	case "followMouse", "mainScreen", "builtInScreen", "externalScreen":
	default:
		s.ScreenFollowMode = "followMouse"
	}
	if s.SkippedUpdateVersion != nil {
		if parsed, ok := parseSemver(*s.SkippedUpdateVersion); ok {
			s.SkippedUpdateVersion = &parsed
		} else {
			s.SkippedUpdateVersion = nil
		}
	}
	switch strings.ToLower(s.ShellMode) {
	case "island":
		s.ShellMode = "island"
	case "sidebar":
		s.ShellMode = "sidebar"
	default:
		s.ShellMode = "island"
	}
	if strings.EqualFold(strings.TrimSpace(s.SidebarEdge), "left") {
		s.SidebarEdge = "left"
	} else {
		s.SidebarEdge = "right"
	}
	s.SidebarWidth = placement.ClampSidebarWidth(s.SidebarWidth)
	if s.RemoteChannels != nil {
		for name, config := range s.RemoteChannels {
			if config.SMTPPort <= 0 || config.SMTPPort > 65_535 {
				config.SMTPPort = 465
			}
			s.RemoteChannels[name] = config
		}
	}
	return s
}

func clampInt(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func safeID(id string) bool {
	for _, c := range []byte(id) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func parseSemver(text string) (string, bool) {
	trimmed := strings.TrimPrefix(strings.TrimSpace(text), "v")
	core, _, _ := strings.Cut(trimmed, "-")
	core, _, _ = strings.Cut(core, "+")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return "", false
	}
	for _, part := range parts {
		if part == "" || len(part) > 9 {
			return "", false
		}
		if _, err := strconv.ParseUint(part, 10, 32); err != nil {
			return "", false
		}
	}
	return parts[0] + "." + parts[1] + "." + parts[2], true
}

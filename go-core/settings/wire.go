package settings

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// rustFloat marshals like serde_json: the shortest round-tripping decimal, but
// always carrying a decimal point or exponent (420.0, not 420).
type rustFloat float64

func (f rustFloat) MarshalJSON() ([]byte, error) {
	value := float64(f)
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return []byte("null"), nil
	}
	text := strconv.FormatFloat(value, 'g', -1, 64)
	if !strings.ContainsAny(text, ".eE") {
		text += ".0"
	}
	return []byte(text), nil
}

// wireSettings fixes the field order to the Rust struct's declaration order.
// encoding/json emits struct fields in declaration order, so the bytes match.
type wireSettings struct {
	Appearance               string                 "json:\"appearance\""
	ShellMode                string                 "json:\"shell_mode\""
	SidebarEdge              string                 "json:\"sidebar_edge\""
	SidebarWidth             rustFloat              "json:\"sidebar_width\""
	DockEdge                 string                 "json:\"dock_edge\""
	DockAnchor               rustFloat              "json:\"dock_anchor\""
	CollapseDelay            rustFloat              "json:\"collapse_delay\""
	SampleInterval           rustFloat              "json:\"sample_interval\""
	IdleSampleInterval       rustFloat              "json:\"idle_sample_interval\""
	WorkingWindow            rustFloat              "json:\"working_window\""
	MinWorkingHold           rustFloat              "json:\"min_working_hold\""
	ActiveSessionWindow      rustFloat              "json:\"active_session_window\""
	RunawayCPUAlert          bool                   "json:\"runaway_cpu_alert\""
	RunawayCPUThreshold      rustFloat              "json:\"runaway_cpu_threshold\""
	RunawayDurationThreshold rustFloat              "json:\"runaway_duration_threshold\""
	CPUThreshold             rustFloat              "json:\"cpu_threshold\""
	BatterySaverEnabled      bool                   "json:\"battery_saver_enabled\""
	TokenAlertEnabled        bool                   "json:\"token_alert_enabled\""
	AutoAnomaliesAlert       bool                   "json:\"auto_anomalies_alert\""
	RemoteKind               string                 "json:\"remote_kind\""
	RemotePolicy             wirePolicy             "json:\"remote_policy\""
	RemoteChannels           map[string]wireChannel "json:\"remote_channels\""
	TokenAlertThreshold      int64                  "json:\"token_alert_threshold\""
	DailyTokenBudget         int64                  "json:\"daily_token_budget\""
	OTLPEnabled              bool                   "json:\"otlp_enabled\""
	OTLPEndpoint             string                 "json:\"otlp_endpoint\""
	OTLPInterval             rustFloat              "json:\"otlp_interval\""
	ToolTokenBudgets         map[string]int64       "json:\"tool_token_budgets\""
	BudgetAlertEnabled       bool                   "json:\"budget_alert_enabled\""
	NotificationPolicy       string                 "json:\"notification_policy\""
	PlayCompletionSound      bool                   "json:\"play_completion_sound\""
	DisabledAgents           []string               "json:\"disabled_agents\""
	LaunchAtLogin            bool                   "json:\"launch_at_login\""
	HideDockedSliver         bool                   "json:\"hide_docked_sliver\""
	CompactView              bool                   "json:\"compact_view\""
	GlobalHotKeyEnabled      bool                   "json:\"global_hot_key_enabled\""
	MenuBarBadgeMode         string                 "json:\"menu_bar_badge_mode\""
	ScreenFollowMode         string                 "json:\"screen_follow_mode\""
	SkippedUpdateVersion     *string                "json:\"skipped_update_version\""
}

type wirePolicy struct {
	MasterEnabled   bool   "json:\"master_enabled\""
	SendCompleted   bool   "json:\"send_completed\""
	SendAttention   bool   "json:\"send_attention\""
	SendCostSpike   bool   "json:\"send_cost_spike\""
	SendQuestion    bool   "json:\"send_question\""
	SendFailure     bool   "json:\"send_failure\""
	SendReview      bool   "json:\"send_review\""
	SendSchedule    bool   "json:\"send_schedule\""
	SendChief       bool   "json:\"send_chief\""
	ThrottleSeconds int64  "json:\"throttle_seconds\""
	QuietStart      string "json:\"quiet_start\""
	QuietEnd        string "json:\"quiet_end\""
	OnlyWhenAway    bool   "json:\"only_when_away\""
	AwayIdleSeconds int64  "json:\"away_idle_seconds\""
}

type wireChannel struct {
	TopicOrURL          string "json:\"topicOrURL\""
	URLTemplate         string "json:\"urlTemplate\""
	BodyTemplate        string "json:\"bodyTemplate\""
	UseJSONBody         bool   "json:\"useJSONBody\""
	SMTPHost            string "json:\"smtpHost\""
	SMTPPort            int64  "json:\"smtpPort\""
	SMTPUser            string "json:\"smtpUser\""
	SMTPTo              string "json:\"smtpTo\""
	IncludeActionDetail bool   "json:\"includeActionDetail\""
}

func (s Settings) wire() wireSettings {
	channels := make(map[string]wireChannel, len(s.RemoteChannels))
	for name, config := range s.RemoteChannels {
		channels[name] = wireChannel{
			TopicOrURL: config.TopicOrURL, URLTemplate: config.URLTemplate,
			BodyTemplate: config.BodyTemplate, UseJSONBody: config.UseJSONBody,
			SMTPHost: config.SMTPHost, SMTPPort: config.SMTPPort, SMTPUser: config.SMTPUser,
			SMTPTo: config.SMTPTo, IncludeActionDetail: config.IncludeActionDetail,
		}
	}
	if channels == nil {
		channels = map[string]wireChannel{}
	}
	budgets := s.ToolTokenBudgets
	if budgets == nil {
		budgets = map[string]int64{}
	}
	disabled := s.DisabledAgents
	if disabled == nil {
		disabled = []string{}
	}
	return wireSettings{
		Appearance: s.Appearance, ShellMode: s.ShellMode, SidebarEdge: s.SidebarEdge,
		SidebarWidth: rustFloat(s.SidebarWidth), DockEdge: s.DockEdge, DockAnchor: rustFloat(s.DockAnchor),
		CollapseDelay: rustFloat(s.CollapseDelay), SampleInterval: rustFloat(s.SampleInterval),
		IdleSampleInterval: rustFloat(s.IdleSampleInterval), WorkingWindow: rustFloat(s.WorkingWindow),
		MinWorkingHold: rustFloat(s.MinWorkingHold), ActiveSessionWindow: rustFloat(s.ActiveSessionWindow),
		RunawayCPUAlert: s.RunawayCPUAlert, RunawayCPUThreshold: rustFloat(s.RunawayCPUThreshold),
		RunawayDurationThreshold: rustFloat(s.RunawayDurationThreshold), CPUThreshold: rustFloat(s.CPUThreshold),
		BatterySaverEnabled: s.BatterySaverEnabled, TokenAlertEnabled: s.TokenAlertEnabled,
		AutoAnomaliesAlert: s.AutoAnomaliesAlert, RemoteKind: s.RemoteKind,
		RemotePolicy: wirePolicy{
			MasterEnabled: s.RemotePolicy.MasterEnabled, SendCompleted: s.RemotePolicy.SendCompleted,
			SendAttention: s.RemotePolicy.SendAttention, SendCostSpike: s.RemotePolicy.SendCostSpike,
			SendQuestion: s.RemotePolicy.SendQuestion, SendFailure: s.RemotePolicy.SendFailure,
			SendReview: s.RemotePolicy.SendReview, SendSchedule: s.RemotePolicy.SendSchedule,
			SendChief: s.RemotePolicy.SendChief, ThrottleSeconds: s.RemotePolicy.ThrottleSeconds,
			QuietStart: s.RemotePolicy.QuietStart, QuietEnd: s.RemotePolicy.QuietEnd,
			OnlyWhenAway: s.RemotePolicy.OnlyWhenAway, AwayIdleSeconds: s.RemotePolicy.AwayIdleSeconds,
		},
		RemoteChannels: channels, TokenAlertThreshold: s.TokenAlertThreshold,
		DailyTokenBudget: s.DailyTokenBudget, OTLPEnabled: s.OTLPEnabled,
		OTLPEndpoint: s.OTLPEndpoint, OTLPInterval: rustFloat(s.OTLPInterval),
		ToolTokenBudgets: budgets, BudgetAlertEnabled: s.BudgetAlertEnabled,
		NotificationPolicy: s.NotificationPolicy, PlayCompletionSound: s.PlayCompletionSound,
		DisabledAgents: disabled, LaunchAtLogin: s.LaunchAtLogin, HideDockedSliver: s.HideDockedSliver,
		CompactView: s.CompactView, GlobalHotKeyEnabled: s.GlobalHotKeyEnabled,
		MenuBarBadgeMode: s.MenuBarBadgeMode, ScreenFollowMode: s.ScreenFollowMode,
		SkippedUpdateVersion: s.SkippedUpdateVersion,
	}
}

// MarshalJSON keeps the API wire shape identical to the Rust command:
// snake_case keys, so the existing UI can read fields by name.
func (s Settings) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.wire())
}

// Document renders the file bytes the Rust store would write. encoding/json\n// compacts the output of a Marshaler, so callers that need the exact bytes\n// (the store and the parity test) must use this instead of json.Marshal.\nfunc (s Settings) Document() ([]byte, error) {\n\tdata, err := json.MarshalIndent(s.wire(), "", "  ")\n\tif err != nil {\n\t\treturn nil, err\n\t}\n\treturn append(data, 0x0a), nil\n}\// Document renders the file bytes the Rust store would write. encoding/json
// compacts a Marshaler result, so the store and the parity test use this.
func (s Settings) Document() ([]byte, error) {
	data, err := json.MarshalIndent(s.wire(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, 0x0a), nil
}

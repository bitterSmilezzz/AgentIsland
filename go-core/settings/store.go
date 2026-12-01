package settings

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type rawSettings map[string]json.RawMessage

func decode(data []byte) (Settings, error) {
	s := Default()
	var raw rawSettings
	if err := json.Unmarshal(data, &raw); err != nil {
		return s, err
	}
	assignString(raw, "appearance", &s.Appearance)
	assignString(raw, "shell_mode", &s.ShellMode)
	assignString(raw, "sidebar_edge", &s.SidebarEdge)
	assignFloat(raw, "sidebar_width", &s.SidebarWidth)
	assignString(raw, "dock_edge", &s.DockEdge)
	assignFloat(raw, "dock_anchor", &s.DockAnchor)
	assignFloat(raw, "collapse_delay", &s.CollapseDelay)
	assignFloat(raw, "sample_interval", &s.SampleInterval)
	assignFloat(raw, "idle_sample_interval", &s.IdleSampleInterval)
	assignFloat(raw, "working_window", &s.WorkingWindow)
	assignFloat(raw, "min_working_hold", &s.MinWorkingHold)
	assignFloat(raw, "active_session_window", &s.ActiveSessionWindow)
	assignBool(raw, "runaway_cpu_alert", &s.RunawayCPUAlert)
	assignFloat(raw, "runaway_cpu_threshold", &s.RunawayCPUThreshold)
	assignFloat(raw, "runaway_duration_threshold", &s.RunawayDurationThreshold)
	assignFloat(raw, "cpu_threshold", &s.CPUThreshold)
	assignBool(raw, "battery_saver_enabled", &s.BatterySaverEnabled)
	assignBool(raw, "token_alert_enabled", &s.TokenAlertEnabled)
	assignBool(raw, "auto_anomalies_alert", &s.AutoAnomaliesAlert)
	assignString(raw, "remote_kind", &s.RemoteKind)
	assignInt(raw, "token_alert_threshold", &s.TokenAlertThreshold)
	assignInt(raw, "daily_token_budget", &s.DailyTokenBudget)
	assignBool(raw, "otlp_enabled", &s.OTLPEnabled)
	assignString(raw, "gateway_state_dir", &s.GatewayStateDir)
	assignString(raw, "gateway_config_path", &s.GatewayConfigPath)
	assignString(raw, "otlp_endpoint", &s.OTLPEndpoint)
	assignFloat(raw, "otlp_interval", &s.OTLPInterval)
	assignBool(raw, "budget_alert_enabled", &s.BudgetAlertEnabled)
	assignString(raw, "notification_policy", &s.NotificationPolicy)
	assignBool(raw, "play_completion_sound", &s.PlayCompletionSound)
	assignBool(raw, "launch_at_login", &s.LaunchAtLogin)
	assignBool(raw, "hide_docked_sliver", &s.HideDockedSliver)
	assignBool(raw, "compact_view", &s.CompactView)
	assignBool(raw, "global_hot_key_enabled", &s.GlobalHotKeyEnabled)
	assignString(raw, "menu_bar_badge_mode", &s.MenuBarBadgeMode)
	assignString(raw, "screen_follow_mode", &s.ScreenFollowMode)
	if value, ok := raw["skipped_update_version"]; ok && string(value) != "null" {
		var version string
		if json.Unmarshal(value, &version) == nil {
			s.SkippedUpdateVersion = &version
		}
	}
	if value, ok := raw["disabled_agents"]; ok {
		var list []string
		if json.Unmarshal(value, &list) == nil && list != nil {
			s.DisabledAgents = list
		}
	}
	if value, ok := raw["tool_token_budgets"]; ok {
		var budgets map[string]int64
		if json.Unmarshal(value, &budgets) == nil && budgets != nil {
			s.ToolTokenBudgets = budgets
		}
	}
	if value, ok := raw["remote_channels"]; ok {
		var channels map[string]ChannelConfig
		if json.Unmarshal(value, &channels) == nil && channels != nil {
			s.RemoteChannels = channels
		}
	}
	if value, ok := raw["remote_policy"]; ok {
		var policy struct {
			MasterEnabled   *bool   "json:\"master_enabled\""
			SendCompleted   *bool   "json:\"send_completed\""
			SendAttention   *bool   "json:\"send_attention\""
			SendCostSpike   *bool   "json:\"send_cost_spike\""
			SendQuestion    *bool   "json:\"send_question\""
			SendFailure     *bool   "json:\"send_failure\""
			SendReview      *bool   "json:\"send_review\""
			SendSchedule    *bool   "json:\"send_schedule\""
			SendChief       *bool   "json:\"send_chief\""
			ThrottleSeconds *int64  "json:\"throttle_seconds\""
			QuietStart      *string "json:\"quiet_start\""
			QuietEnd        *string "json:\"quiet_end\""
			OnlyWhenAway    *bool   "json:\"only_when_away\""
			AwayIdleSeconds *int64  "json:\"away_idle_seconds\""
		}
		if json.Unmarshal(value, &policy) == nil {
			if policy.MasterEnabled != nil {
				s.RemotePolicy.MasterEnabled = *policy.MasterEnabled
			}
			if policy.SendCompleted != nil {
				s.RemotePolicy.SendCompleted = *policy.SendCompleted
			}
			if policy.SendAttention != nil {
				s.RemotePolicy.SendAttention = *policy.SendAttention
			}
			if policy.SendCostSpike != nil {
				s.RemotePolicy.SendCostSpike = *policy.SendCostSpike
			}
			if policy.SendQuestion != nil {
				s.RemotePolicy.SendQuestion = *policy.SendQuestion
			}
			if policy.SendFailure != nil {
				s.RemotePolicy.SendFailure = *policy.SendFailure
			}
			if policy.SendReview != nil {
				s.RemotePolicy.SendReview = *policy.SendReview
			}
			if policy.SendSchedule != nil {
				s.RemotePolicy.SendSchedule = *policy.SendSchedule
			}
			if policy.SendChief != nil {
				s.RemotePolicy.SendChief = *policy.SendChief
			}
			if policy.ThrottleSeconds != nil {
				s.RemotePolicy.ThrottleSeconds = *policy.ThrottleSeconds
			}
			if policy.QuietStart != nil {
				s.RemotePolicy.QuietStart = *policy.QuietStart
			}
			if policy.QuietEnd != nil {
				s.RemotePolicy.QuietEnd = *policy.QuietEnd
			}
			if policy.OnlyWhenAway != nil {
				s.RemotePolicy.OnlyWhenAway = *policy.OnlyWhenAway
			}
			if policy.AwayIdleSeconds != nil {
				s.RemotePolicy.AwayIdleSeconds = *policy.AwayIdleSeconds
			}
		}
	}
	return s, nil
}

func assignString(raw rawSettings, key string, target *string) {
	if value, ok := raw[key]; ok {
		var text string
		if json.Unmarshal(value, &text) == nil {
			*target = text
		}
	}
}

func assignFloat(raw rawSettings, key string, target *float64) {
	if value, ok := raw[key]; ok {
		var number float64
		if json.Unmarshal(value, &number) == nil {
			*target = number
		}
	}
}

func assignInt(raw rawSettings, key string, target *int64) {
	if value, ok := raw[key]; ok {
		var number int64
		if json.Unmarshal(value, &number) == nil {
			*target = number
		}
	}
}

func assignBool(raw rawSettings, key string, target *bool) {
	if value, ok := raw[key]; ok {
		var flag bool
		if json.Unmarshal(value, &flag) == nil {
			*target = flag
		}
	}
}

type Store struct{ dir string }

func NewStore(dir string) Store { return Store{dir: dir} }

func (s Store) path() string { return filepath.Join(s.dir, "settings.json") }

// ReadOnly reads settings without archiving a damaged file.
func (s Store) ReadOnly() (Settings, error) {
	if s.dir == "" {
		return Default(), nil
	}
	data, err := os.ReadFile(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Settings{}, err
	}
	parsed, err := decode(data)
	return parsed.Normalized(), err
}

// Load archives an unparseable file before falling back to defaults, matching
// the Rust store: the broken file is the user's data, not garbage.
func (s Store) Load() Settings {
	data, err := os.ReadFile(s.path())
	if err != nil {
		return Default()
	}
	parsed, err := decode(data)
	if err != nil {
		s.stash()
		return Default()
	}
	return parsed.Normalized()
}

func (s Store) stash() string {
	info, err := os.Stat(s.path())
	if err != nil {
		return ""
	}
	stamp := info.ModTime().UnixMilli()
	base := filepath.Base(s.path())
	for n := 0; n < 64; n++ {
		name := base + ".broken-" + strconv.FormatInt(stamp, 10)
		if n > 0 {
			name += "-" + strconv.Itoa(n)
		}
		target := filepath.Join(s.dir, name)
		if _, err := os.Lstat(target); err == nil {
			continue
		}
		if err := os.Rename(s.path(), target); err != nil {
			return ""
		}
		return name
	}
	return ""
}

// Save publishes atomically and refuses to overwrite a file it cannot parse.
func (s Store) Save(value Settings) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	if data, err := os.ReadFile(s.path()); err == nil {
		if _, err := decode(data); err != nil {
			s.stash()
		}
	}
	data, err := value.Document()
	if err != nil {
		return err
	}
	if _, err := decode(data); err != nil {
		return err
	}
	file, err := os.CreateTemp(s.dir, ".settings.json.*.tmp")
	if err != nil {
		return err
	}
	staged := file.Name()
	defer os.Remove(staged)
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	readBack, err := os.ReadFile(staged)
	if err != nil || string(readBack) != string(data) {
		return errors.New("staged settings bytes did not survive a read-back")
	}
	return os.Rename(staged, s.path())
}

// Patch applies a partial update. Unknown keys and the two guarded fields are
// refused, exactly as the Rust command does.
func (s Settings) Patch(patch map[string]json.RawMessage) (Settings, error) {
	current, err := json.Marshal(s.wire())
	if err != nil {
		return s, err
	}
	merged := map[string]json.RawMessage{}
	if err := json.Unmarshal(current, &merged); err != nil {
		return s, err
	}
	for key, field := range patch {
		if key == "tool_token_budgets" || key == "skipped_update_version" {
			return s, errors.New("this field is edited from its own page")
		}
		if key == "gateway_state_dir" {
			var directory *string
			if err := json.Unmarshal(field, &directory); err != nil || directory == nil ||
				(*directory != "" && !filepath.IsAbs(*directory)) {
				return s, errors.New("网关状态目录需要绝对路径，留空可解除关联")
			}
		} else if key == "gateway_config_path" {
			var path *string
			if err := json.Unmarshal(field, &path); err != nil || path == nil ||
				(*path != "" && !filepath.IsAbs(*path)) {
				return s, errors.New("网关配置文件需要绝对路径，留空表示不在面板计价")
			}
		} else if _, ok := merged[key]; !ok {
			return s, errors.New("unknown setting: " + key)
		}
		merged[key] = field
	}
	combined, err := json.Marshal(merged)
	if err != nil {
		return s, err
	}
	next, err := decode(combined)
	if err != nil {
		return s, err
	}
	return next.Normalized(), nil
}

var _ fs.FS = os.DirFS(".")
var _ = strings.TrimSpace

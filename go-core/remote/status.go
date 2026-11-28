package remote

import (
	"fmt"
	"strconv"
	"strings"

	"agentisland.local/core/render"

	"agentisland.local/core/settings"
)

func (c Channel) MissingField(config settings.ChannelConfig, hasSecret bool) string {
	switch c {
	case FeishuBot:
		if !hasSecret {
			return "请保存飞书机器人 Webhook 地址"
		}
	case WechatPushPlus, QqPushPlus:
		if !hasSecret {
			return "请保存 PushPlus Token"
		}
	case QqOneBot:
		if _, ok := render.OneBotURL(config.URLTemplate); !ok {
			return "请填写 OneBot HTTP 服务地址（不含认证参数）"
		}
		if id, err := strconv.ParseUint(config.TopicOrURL, 10, 64); err != nil || id == 0 {
			return "请填写有效的 QQ 群号"
		}
	case Ntfy:
		value := strings.TrimSpace(config.TopicOrURL)
		if value == "" {
			return "缺主题名或服务器地址"
		}
		if strings.Contains(value, "/") && !strings.Contains(strings.ToLower(value), "://") {
			return "像是要自建服务器的地址，但少了 http:// 或 https:// 前缀"
		}
		if strings.Contains(value, " ") || !asciiOnly(value) {
			return "主题名只能是无空格的 ASCII 字符"
		}
	case CustomHTTP:
		if config.URLTemplate == "" {
			return "缺发送地址"
		}
		if strings.TrimSpace(config.BodyTemplate) == "" {
			return "缺请求体模板：各家字段名不同，请填写类似 \"title={title}&desp={body}\" 的形状"
		}
		if strings.Contains(config.URLTemplate, "{key}") && !hasSecret {
			return "地址里有 {key} 占位，但钥匙串里还没有密钥"
		}
	case SmtpEmail:
		if config.SMTPHost == "" {
			return "缺 SMTP 服务器地址"
		}
		if config.SMTPUser == "" {
			return "缺发信账号"
		}
		if config.SMTPTo == "" {
			return "缺收件地址"
		}
		if config.SMTPPort != 465 {
			return "仅支持 465（隐式 TLS）；25/587 的 STARTTLS 不支持"
		}
		if !hasSecret {
			return "缺 SMTP 密码/授权码（存钥匙串）"
		}
	}
	return ""
}

func asciiOnly(text string) bool {
	for _, r := range text {
		if r > 127 {
			return false
		}
	}
	return true
}

type EventKind string

const (
	Completed EventKind = "completed"
	Attention EventKind = "attention"
	CostSpike EventKind = "costSpike"
	Question  EventKind = "question"
	Failure   EventKind = "failure"
	Review    EventKind = "review"
	Schedule  EventKind = "schedule"
	Chief     EventKind = "chief"
)

var eventKinds = []EventKind{Completed, Attention, CostSpike, Question, Failure, Review, Schedule, Chief}

// AllEventKinds returns every event type the notifier can deliver, in the
// canonical order. The order is part of the notification contract: the
// contract fixture and the interface copy are checked against this list, so a
// new type added anywhere else shows up as a mismatch instead of a silently
// different summary.
func AllEventKinds() []EventKind {
	kinds := make([]EventKind, len(eventKinds))
	copy(kinds, eventKinds)
	return kinds
}

func (k EventKind) Allowed(policy settings.Policy) bool {
	switch k {
	case Completed:
		return policy.SendCompleted
	case Attention:
		return policy.SendAttention
	case CostSpike:
		return policy.SendCostSpike
	case Question:
		return policy.SendQuestion
	case Failure:
		return policy.SendFailure
	case Review:
		return policy.SendReview
	case Schedule:
		return policy.SendSchedule
	case Chief:
		return policy.SendChief
	}
	return false
}

type Presence struct {
	ScreenLocked  bool
	DisplayAsleep bool
	IdleSeconds   *float64
}

func Normalize(policy settings.Policy) settings.Policy {
	policy.ThrottleSeconds = clamp(policy.ThrottleSeconds, 15, 3600)
	policy.AwayIdleSeconds = clamp(policy.AwayIdleSeconds, 30, 3600)
	if minutes(policy.QuietStart) < 0 {
		policy.QuietStart = ""
	}
	if minutes(policy.QuietEnd) < 0 {
		policy.QuietEnd = ""
	}
	if (policy.QuietStart == "") != (policy.QuietEnd == "") {
		policy.QuietStart, policy.QuietEnd = "", ""
	}
	return policy
}

func clamp(value, low, high int64) int64 {
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

func minutes(text string) int {
	hours, mins, ok := strings.Cut(text, ":")
	if !ok {
		return -1
	}
	hour, hourErr := strconv.ParseInt(hours, 10, 64)
	minute, minuteErr := strconv.ParseInt(mins, 10, 64)
	if hourErr != nil || minuteErr != nil || hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return -1
	}
	return int(hour*60 + minute)
}

func InQuietHours(policy settings.Policy, minutesOfDay int) bool {
	p := Normalize(policy)
	if p.QuietStart == "" || p.QuietEnd == "" {
		return false
	}
	start, end := minutes(p.QuietStart), minutes(p.QuietEnd)
	if start == end {
		return false
	}
	if start < end {
		return minutesOfDay >= start && minutesOfDay < end
	}
	return minutesOfDay >= start || minutesOfDay < end
}

func IsAway(policy settings.Policy, presence Presence) bool {
	if presence.ScreenLocked || presence.DisplayAsleep {
		return true
	}
	if presence.IdleSeconds == nil {
		return true
	}
	return *presence.IdleSeconds >= float64(Normalize(policy).AwayIdleSeconds)
}

func PresentReason(policy settings.Policy, presence Presence) string {
	if presence.IdleSeconds == nil {
		return "取不到输入时长"
	}
	return fmt.Sprintf("距上次输入 %d 秒，未达 %d 秒", int64(*presence.IdleSeconds), Normalize(policy).AwayIdleSeconds)
}

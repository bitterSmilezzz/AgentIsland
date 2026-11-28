// Package remote mirrors the Rust notification decision layer.
package remote

import (
	"strings"

	"agentisland.local/core/settings"
)

const Service = "com.agentisland.remote"

type Channel string

const (
	Ntfy           Channel = "ntfy"
	FeishuBot      Channel = "feishuBot"
	WechatPushPlus Channel = "wechatPushPlus"
	QqPushPlus     Channel = "qqPushPlus"
	QqOneBot       Channel = "qqOneBot"
	CustomHTTP     Channel = "customHTTP"
	SmtpEmail      Channel = "smtpEmail"
)

var allChannels = []Channel{Ntfy, FeishuBot, WechatPushPlus, QqPushPlus, QqOneBot, CustomHTTP, SmtpEmail}

func Parse(raw string) (Channel, bool) {
	for _, channel := range allChannels {
		if string(channel) == raw {
			return channel, true
		}
	}
	return "", false
}

func ResolveKind(raw string) (Channel, string) {
	if channel, ok := Parse(raw); ok {
		return channel, ""
	}
	return Ntfy, raw
}

func (c Channel) Label() string {
	switch c {
	case FeishuBot:
		return "飞书群机器人"
	case WechatPushPlus:
		return "微信（PushPlus）"
	case QqPushPlus:
		return "QQ（PushPlus）"
	case QqOneBot:
		return "QQ 群（OneBot 11）"
	case CustomHTTP:
		return "自定义 HTTP（微信 Server酱 / PushPlus / 企微 / 钉钉…）"
	case SmtpEmail:
		return "邮箱（SMTP）"
	default:
		return "ntfy 推送"
	}
}

func (c Channel) SecretName() string {
	return "remote." + string(c)
}

func (c Channel) InsecureEndpoint(config settings.ChannelConfig) string {
	url := config.TopicOrURL
	switch c {
	case SmtpEmail, FeishuBot, WechatPushPlus, QqPushPlus:
		return ""
	case CustomHTTP, QqOneBot:
		url = config.URLTemplate
	}
	if strings.HasPrefix(strings.ToLower(url), "http://") {
		return "地址是明文 http://：密钥与通知内容会明文经过路径上的每一跳，建议换成 https://"
	}
	return ""
}

func (c Channel) PlaintextSecret(config settings.ChannelConfig) string {
	url := config.URLTemplate
	if c == Ntfy {
		url = config.TopicOrURL
	}
	if url == "" || strings.Contains(url, "{key}") {
		return ""
	}
	lowered := strings.ToLower(url)
	suspicious := strings.Contains(lowered, "key=") || strings.Contains(lowered, "token=") || strings.Contains(lowered, ".send")
	for _, part := range strings.Split(url, "/") {
		if looksLikeToken(part) {
			suspicious = true
		}
	}
	if suspicious {
		return "地址里像是直接粘了密钥：它会明文存进配置并显示在预览里。请把密钥那段改成 {key}，值放钥匙串"
	}
	return ""
}

func looksLikeToken(text string) bool {
	if len(text) < 16 {
		return false
	}
	for _, r := range text {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

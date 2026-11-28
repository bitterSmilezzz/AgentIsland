package remote

import "agentisland.local/core/settings"

const Limitations = "默认仅发送 Agent 名与状态，不含命令、路径与消息原文。飞书支持群机器人及可选签名；微信通过 PushPlus 公众号接收；QQ 可通过 PushPlus 已绑定的机器人接收，也可直连已运行的 OneBot 11 HTTP 群机器人。平台受理不代表手机收到或已读。自定义 HTTP 仅检查 HTTP 状态，不解析第三方业务回执。邮箱仅支持 465 隐式 TLS。凭据只进系统钥匙串。离开判定使用显示器睡眠与无输入时长，信号不可用时放行。"

type Status struct {
	Kind             string          `json:"kind"`
	UnrecognizedKind *string         `json:"unrecognizedKind,omitempty"`
	Label            string          `json:"label"`
	SecretName       string          `json:"secretName"`
	CredentialStored bool            `json:"credentialStored"`
	Readiness        *string         `json:"readiness,omitempty"`
	InsecureEndpoint *string         `json:"insecureEndpoint,omitempty"`
	PlaintextSecret  *string         `json:"plaintextSecret,omitempty"`
	Policy           settings.Policy `json:"policy"`
	QuietNow         bool            `json:"quietNow"`
	AwayNow          bool            `json:"awayNow"`
	AwayReason       string          `json:"awayReason"`
	Allows           [][2]any        `json:"allows"`
	Throttled        int             `json:"throttled"`
	Limitations      string          `json:"limitations"`
}

func BuildStatus(kindRaw string, channels map[string]settings.ChannelConfig, policy settings.Policy, hasSecret bool, minutesOfDay int, presence Presence) Status {
	channel, unrecognized := ResolveKind(kindRaw)
	config := channels[string(channel)]
	policy = Normalize(policy)
	status := Status{Kind: string(channel), Label: channel.Label(), SecretName: channel.SecretName(), CredentialStored: hasSecret, Policy: policy, QuietNow: InQuietHours(policy, minutesOfDay), AwayNow: IsAway(policy, presence), AwayReason: PresentReason(policy, presence), Limitations: Limitations}
	if unrecognized != "" {
		status.UnrecognizedKind = &unrecognized
	}
	if missing := channel.MissingField(config, hasSecret); missing != "" {
		status.Readiness = &missing
	}
	if insecure := channel.InsecureEndpoint(config); insecure != "" {
		status.InsecureEndpoint = &insecure
	}
	if plaintext := channel.PlaintextSecret(config); plaintext != "" {
		status.PlaintextSecret = &plaintext
	}
	for _, kind := range eventKinds {
		status.Allows = append(status.Allows, [2]any{string(kind), kind.Allowed(policy)})
	}
	return status
}

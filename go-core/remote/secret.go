package remote

import (
	"encoding/json"
	"net/url"
	"strings"
)

// SecretResult mirrors the Rust serialized write result.
type SecretResult struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason,omitempty"`
}

// secretBackend is swappable in tests; production uses the macOS Keychain.
type secretBackend interface {
	exists(name string) bool
	read(name string) (string, bool)
	write(name, value string) error
	remove(name string) bool
}

var secrets secretBackend = nativeSecrets{}

// SecretExists reports whether a channel credential is stored. Used by the
// status view; the value is never loaded.
func SecretExists(name string) bool {
	return secrets.exists(name)
}

// SecretRead returns one credential for the send path.
func SecretRead(name string) (string, bool) {
	return secrets.read(name)
}

// SecretDelete removes the channel credential.
func SecretDelete(name string) bool {
	return secrets.remove(name)
}

func refused(reason string) SecretResult {
	return SecretResult{Kind: "refused", Reason: reason}
}

// SetSecret validates and stores one channel credential. An empty value means
// delete, matching the settings page clearing the field and saving.
func SetSecret(channel Channel, raw string) SecretResult {
	value := strings.TrimSpace(raw)
	if channel == Ntfy {
		return refused("ntfy 不需要单独保存密钥")
	}
	if value == "" {
		if !secrets.remove(channel.SecretName()) {
			return refused("钥匙串里本来就没有这一条")
		}
		return SecretResult{Kind: "ok"}
	}
	if channel == FeishuBot && !validFeishuSecret(value) {
		return refused("请填写有效的飞书 HTTPS 群机器人 Webhook 地址")
	}
	if channel == QqOneBot && strings.ContainsAny(value, " \t\r\n") {
		return refused("访问令牌不能包含空格或换行")
	}
	if err := secrets.write(channel.SecretName(), value); err != nil {
		return refused("钥匙串写入被拒绝：" + err.Error())
	}
	return SecretResult{Kind: "ok"}
}

func validFeishuSecret(raw string) bool {
	webhook := strings.TrimSpace(raw)
	var payload struct {
		Webhook string `json:"webhook"`
	}
	if strings.HasPrefix(webhook, "{") {
		if json.Unmarshal([]byte(webhook), &payload) != nil || payload.Webhook == "" {
			return false
		}
		webhook = payload.Webhook
	}
	parsed, err := url.Parse(webhook)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() != "open.feishu.cn" || parsed.Port() != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	token := strings.TrimPrefix(parsed.Path, "/open-apis/bot/v2/hook/")
	if token == parsed.Path || token == "" {
		return false
	}
	for _, r := range token {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-') {
			return false
		}
	}
	return true
}

// SecretReadFor is the settings-safe accessor used by the future sender.
func SecretReadFor(channel Channel) (string, bool) {
	return secrets.read(channel.SecretName())
}

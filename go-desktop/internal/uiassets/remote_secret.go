package uiassets

import (
	"encoding/json"
	"net/http"
	"strings"

	"agentisland.local/core/remote"
	"agentisland.local/core/settings"
)

func (a *API) remoteChannel() remote.Channel {
	cfg := settings.Default()
	if a.SettingsDir != "" {
		cfg = settings.NewStore(a.SettingsDir).Load()
	}
	channel, _ := remote.ResolveKind(cfg.RemoteKind)
	return channel
}

func (a *API) remoteSecretSet(w http.ResponseWriter, args json.RawMessage) {
	var input struct {
		Value *string `json:"value"`
	}
	if json.Unmarshal(args, &input) != nil || input.Value == nil {
		writeJSON(w, remote.SecretResult{Kind: "refused", Reason: "参数无效"})
		return
	}
	// The settings page uses a separate command for explicit deletion.
	if strings.TrimSpace(*input.Value) == "" {
		writeJSON(w, remote.SecretResult{Kind: "refused", Reason: "凭据不能为空，请使用单独的删除操作。"})
		return
	}
	writeJSON(w, remote.SetSecret(a.remoteChannel(), *input.Value))
}

func (a *API) remoteSecretDelete(w http.ResponseWriter) {
	writeJSON(w, remote.SecretDelete(a.remoteChannel().SecretName()))
}

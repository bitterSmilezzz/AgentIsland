package uiassets

import (
	"encoding/json"
	"net/http"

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
	if json.Unmarshal(args, &input) != nil {
		writeJSON(w, remote.SecretResult{Kind: "refused", Reason: "参数无效"})
		return
	}
	value := ""
	if input.Value != nil {
		value = *input.Value
	}
	writeJSON(w, remote.SetSecret(a.remoteChannel(), value))
}

func (a *API) remoteSecretDelete(w http.ResponseWriter) {
	writeJSON(w, remote.SecretDelete(a.remoteChannel().SecretName()))
}

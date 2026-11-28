package uiassets

import (
	"net/http"

	"agentisland.local/core/remote"
	"agentisland.local/core/settings"
)

func (a *API) remoteSendTest(w http.ResponseWriter) {
	cfg := settings.Default()
	if a.SettingsDir != "" {
		cfg = settings.NewStore(a.SettingsDir).Load()
	}
	channel, _ := remote.ResolveKind(cfg.RemoteKind)
	result := a.remoteNotifierInstance().SendTest(cfg.RemotePolicy, channel, cfg.RemoteChannels[string(channel)], a.now())
	writeJSON(w, result)
}

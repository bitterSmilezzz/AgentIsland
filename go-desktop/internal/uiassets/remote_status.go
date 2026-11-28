package uiassets

import (
	"net/http"

	"agentisland.local/core/remote"
	"agentisland.local/core/settings"
)

func (a *API) remoteStatus(w http.ResponseWriter) {
	cfg := settings.Default()
	if a.SettingsDir != "" {
		cfg = settings.NewStore(a.SettingsDir).Load()
	}
	channel, _ := remote.ResolveKind(cfg.RemoteKind)
	now := a.now()
	minutesOfDay := now.Hour()*60 + now.Minute()
	status := remote.BuildStatus(cfg.RemoteKind, cfg.RemoteChannels, cfg.RemotePolicy, remote.SecretExists(channel.SecretName()), minutesOfDay, remote.PresenceSignals())
	status.Throttled = a.remoteNotifierInstance().ThrottleKeys()
	writeJSON(w, status)
}

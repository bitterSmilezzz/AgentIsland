package uiassets

import (
	"net/http"

	"agentisland.local/core/remote"
	"agentisland.local/core/settings"
)

// presenceSignals returns the injected presence signals, or the native
// probes when nothing was injected.
func (a *API) presenceSignals() remote.Presence {
	if a.Presence != nil {
		return a.Presence()
	}
	return remote.PresenceSignals()
}

func (a *API) remoteStatus(w http.ResponseWriter) {
	cfg := settings.Default()
	if a.SettingsDir != "" {
		cfg = settings.NewStore(a.SettingsDir).Load()
	}
	channel, _ := remote.ResolveKind(cfg.RemoteKind)
	now := a.now()
	minutesOfDay := now.Hour()*60 + now.Minute()
	status := remote.BuildStatus(cfg.RemoteKind, cfg.RemoteChannels, cfg.RemotePolicy, remote.SecretExists(channel.SecretName()), minutesOfDay, a.presenceSignals())
	status.Throttled = a.remoteNotifierInstance().ThrottleKeys()
	writeJSON(w, status)
}

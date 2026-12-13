package uiassets

import (
	"agentisland.local/core/events"
	"agentisland.local/core/remote"
	"agentisland.local/core/render"
	"agentisland.local/core/settings"
)

// RemoteEvent feeds one server-side event into outbound policy. Network sends
// happen off the sampling thread; the decision and history stay shared.
func (a *API) RemoteEvent(event events.Event) {
	if a == nil || a.Notifier == nil || event.ExternallyDelivered {
		return
	}
	kind, ok := render.ParseEventKind(event.EventType)
	if !ok {
		return
	}
	// event.ID is the queue's identity for this event. Passing it lets the notifier
	// treat a repeated delivery of the same event as a repeat, which the AgentID|Kind
	// time window cannot do on its own.
	inputs := render.Inputs{EventID: event.ID, AgentID: event.AgentID, AgentName: event.AgentName, Kind: kind, Seconds: event.Duration, Message: event.Message, ActionDetail: event.Detail}
	go a.dispatchRemote(inputs)
}

func (a *API) dispatchRemote(inputs render.Inputs) {
	cfg := settings.Default()
	if a.SettingsDir != "" {
		cfg = settings.NewStore(a.SettingsDir).Load()
	}
	channel, _ := remote.ResolveKind(cfg.RemoteKind)
	a.Notifier.Dispatch(inputs, cfg.RemotePolicy, channel, cfg.RemoteChannels[string(channel)], a.presenceSignals())
}

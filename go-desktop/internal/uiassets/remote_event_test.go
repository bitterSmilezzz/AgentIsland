package uiassets

import (
	"testing"
	"time"

	"agentisland.local/core/events"
	"agentisland.local/core/remote"
	"agentisland.local/core/render"
	"agentisland.local/core/settings"
)

func TestAutomaticDispatchUsesSharedNotifierHistory(t *testing.T) {
	dir := t.TempDir()
	cfg := settings.Default()
	cfg.RemoteKind = "customHTTP"
	cfg.RemoteChannels["customHTTP"] = settings.ChannelConfig{URLTemplate: "https://example.test/send", BodyTemplate: "title={title}&desp={body}"}
	cfg.RemotePolicy.MasterEnabled = true
	cfg.RemotePolicy.SendCompleted = true
	if err := settings.NewStore(dir).Save(cfg); err != nil {
		t.Fatal(err)
	}
	api := &API{SettingsDir: dir, Notifier: remote.NewNotifierWithProbe(func(render.Request) bool { return true }, func(remote.Channel) (string, bool) { return "token", true })}
	api.dispatchRemote(render.Inputs{AgentID: "synthetic", AgentName: "Synthetic", Kind: render.EventCompleted, Seconds: 12})
	recent := api.remoteNotifierInstance().Recent()
	if len(recent) != 1 || !recent[0].Accepted || recent[0].Title == "" {
		t.Fatalf("automatic dispatch history: %+v", recent)
	}
}
// RemoteEvent is the only entry the monitor calls, so its three guards decide
// whether a notification is attempted at all. A missing notifier must be a
// no-op rather than a panic on the sampling path, and an event the source
// already delivered must not be sent again.
func TestRemoteEventGuardsDecideWhetherAnythingIsSent(t *testing.T) {
	dir := t.TempDir()
	cfg := settings.Default()
	cfg.RemoteKind = "customHTTP"
	cfg.RemoteChannels["customHTTP"] = settings.ChannelConfig{URLTemplate: "https://example.test/send", BodyTemplate: "title={title}&desp={body}"}
	cfg.RemotePolicy.MasterEnabled = true
	cfg.RemotePolicy.SendCompleted = true
	if err := settings.NewStore(dir).Save(cfg); err != nil {
		t.Fatal(err)
	}
	newAPI := func() *API {
		return &API{SettingsDir: dir, Notifier: remote.NewNotifierWithProbe(func(render.Request) bool { return true }, func(remote.Channel) (string, bool) { return "token", true })}
	}

	// "Nothing was sent" is not observable on its own: an absent guard looks
	// identical. Send a normally-delivered event first so the count has moved,
	// then prove the externally-delivered one does not move it further.
	api := newAPI()
	api.RemoteEvent(events.Event{EventType: "completed", AgentID: "a", AgentName: "A", Duration: 1})
	waitForHistory(t, api, 1, "a matching event must be dispatched")
	// A different agent id, so the only thing that can suppress this one is the
	// guard under test (an identical event could be stopped by de-duplication).
	api.RemoteEvent(events.Event{EventType: "completed", AgentID: "other", AgentName: "Other", Duration: 2, ExternallyDelivered: true})
	waitForHistory(t, api, 1, "an externally delivered event must not be sent again")

	// An unknown event type is not a notification trigger.
	api = newAPI()
	api.RemoteEvent(events.Event{EventType: "not-a-kind", AgentID: "a", AgentName: "A"})
	waitForHistory(t, api, 0, "an unparsable event type must not dispatch")

	// A nil notifier must be a no-op, not a panic.
	api = &API{SettingsDir: dir}
	api.RemoteEvent(events.Event{EventType: "completed", AgentID: "a", AgentName: "A"})

	// A real event reaches the shared history exactly once.
	api = newAPI()
	api.RemoteEvent(events.Event{EventType: "completed", AgentID: "a", AgentName: "A", Duration: 12})
	waitForHistory(t, api, 1, "a matching event must be dispatched once")
}

// waitForHistory polls the shared history until it reaches want, then asserts
// nothing extra arrived. Dispatch runs off the sampling thread, so the count is
// the only stable observable.
func waitForHistory(t *testing.T, api *API, want int, why string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(api.remoteNotifierInstance().Recent()) >= want {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	recent := api.remoteNotifierInstance().Recent()
	if len(recent) != want {
		t.Fatalf("%s: history has %d entries: %+v", why, len(recent), recent)
	}
}

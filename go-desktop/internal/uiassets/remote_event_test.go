package uiassets

import (
	"testing"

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

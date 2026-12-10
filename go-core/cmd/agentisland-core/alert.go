package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/alertstate"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/remote"
	"agentisland.local/core/render"
	"agentisland.local/core/settings"
)

// alertAnswer is the one JSON shape check and fire both print, so a script can
// compare a preview with what actually happened without a second schema.
type alertAnswer struct {
	Metric    string           `json:"metric"`
	Value     *float64         `json:"value,omitempty"`
	Limit     float64          `json:"limit"`
	Fired     bool             `json:"fired"`
	Reason    string           `json:"reason,omitempty"`
	EventKind render.EventKind `json:"event_kind,omitempty"`
	Message   string           `json:"message,omitempty"`
	DedupKey  string           `json:"dedup_key,omitempty"`
	// Delivered says whether the notifier accepted the event. It is never true
	// on check: that command decides, it does not send.
	Delivered bool `json:"delivered"`
	// Delivery is the notifier's own answer, in its own words, including why it
	// declined. Empty when nothing was attempted.
	Delivery       string            `json:"delivery,omitempty"`
	DeliveryStatus remote.ResultKind `json:"delivery_status,omitempty"`
	// Attempted separates "sent and accepted" from "the gate said no": delivered
	// stays false for both, and a reader needs the difference.
	Attempted bool `json:"attempted"`
}

// runGatewayAlert decides what to report and, on "fire", actually sends it.
//
// check and fire share the same evaluation so a preview can never disagree with
// the send. The only differences are the side effects: fire takes the state
// lock, consults the handled-window file, and then hands the event to
// remote.Notifier.Dispatch — the notification subsystem's own entry point, with
// its master switch, per-kind switches, quiet hours, away-only rule and throttle
// exactly as the user configured them. A second sender with different rules
// would make the user's switches meaningless.
func runGatewayAlert(args []string) int {
	const usage = "usage: agentisland-core gateway alert <check|fire> --state-dir <dir> --rule <spec>"
	if len(args) == 0 || (args[0] != "check" && args[0] != "fire") {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	command := args[0]
	flags := flag.NewFlagSet("gateway alert "+command, flag.ContinueOnError)
	stateDir := flags.String("state-dir", "", "state directory holding the ledger and the alert state")
	rule := flags.String("rule", "", "one rule: "+gateway.RuleFormat)
	windowMS := flags.Int64("window-ms", 60_000, "lookback and dedup window in milliseconds")
	nowMS := flags.Int64("now", time.Now().UnixMilli(), "reference time in Unix milliseconds")
	channel := flags.String("channel", "", "notification channel to send through (fire only; empty uses the configured one)")
	settingsDir := flags.String("settings-dir", "", "directory holding settings.json (fire only; empty skips sending)")
	presence := flags.String("presence", "read", "away-state source for the away-only gate: read or away")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if *stateDir == "" || *rule == "" || flags.NArg() != 0 {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	if *windowMS <= 0 || *nowMS < 0 {
		fmt.Fprintln(os.Stderr, "gateway: --window-ms must be positive and --now must be nonnegative")
		return 2
	}
	if *presence != "read" && *presence != "away" && *presence != "present" {
		fmt.Fprintln(os.Stderr, "gateway: --presence must be read, away or present")
		return 2
	}
	if command == "check" && (*channel != "" || *settingsDir != "") {
		fmt.Fprintln(os.Stderr, "gateway: --channel and --settings-dir only apply to fire")
		return 2
	}
	threshold, err := gateway.ParseThreshold(*rule)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	threshold.WindowMS = *windowMS

	out := alertAnswer{}
	evaluation, err := evaluateAlert(*stateDir, threshold, *nowMS, *windowMS)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway: read ledger:", err)
		return 1
	}
	out.Metric, out.Limit, out.Fired, out.Reason = evaluation.Metric, evaluation.Limit, evaluation.Fired, evaluation.Reason
	if evaluation.Measured {
		out.Value = &evaluation.Value
	}
	// windowStart is the boundary of the window this run judges, so two runs in
	// the same window share one identity and the next window does not.
	windowStart := *nowMS - *nowMS%*windowMS
	if evaluation.Fired {
		out.EventKind = gateway.AlertEventKind(evaluation.Metric)
		out.Message = gateway.AlertMessage(gateway.Alert{Metric: evaluation.Metric, Value: evaluation.Value, Limit: evaluation.Limit})
		out.DedupKey = gateway.AlertKey(threshold, windowStart)
	}
	if command == "fire" && evaluation.Fired && out.EventKind != "" && *settingsDir != "" {
		code := fireAlert(&out, threshold, *stateDir, *settingsDir, *channel, *presence, *nowMS, windowStart, remote.NewNotifier().DispatchResult)
		if code != 0 {
			return code
		}
	}
	if err := encodeAlert(out); err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	return 0
}

// evaluateAlert reads the journal and evaluates one rule over its window.
func evaluateAlert(stateDir string, threshold gateway.Threshold, nowMS, windowMS int64) (gateway.Evaluation, error) {
	entries, err := ledger.ReadEntries(filepath.Join(stateDir, "ledger"))
	if err != nil {
		return gateway.Evaluation{}, err
	}
	var observation gateway.Observation
	for _, entry := range entries {
		if entry.AtMS <= nowMS-windowMS || entry.AtMS > nowMS {
			continue
		}
		// A cache hit was served without an upstream call. It counts as a served
		// request, but its recorded 0ms is "nothing was measured" — feeding it to
		// the p95 rule makes a slow upstream look fast exactly when caching masks
		// the load, which is when the alert matters most.
		if gateway.IsCacheHit(entry.Upstream) {
			observation.AddServed(string(entry.Status))
			continue
		}
		observation.Add(string(entry.Status), entry.DurationMS, entry.ErrorClass)
	}
	return threshold.Evaluate(observation), nil
}

// fireAlert sends one fired threshold through the notification subsystem.
//
// It returns a process exit code only for real failures; a gate that declines
// (quiet hours, someone at the keyboard, throttle) is a successful run that
// chose not to send, and saying otherwise would make every quiet night look
// like a broken cron job.
type alertDispatch func(render.Inputs, settings.Policy, remote.Channel, settings.ChannelConfig, remote.Presence) remote.Result

func fireAlert(out *alertAnswer, threshold gateway.Threshold, stateDir, settingsDir, channelName, presenceMode string, nowMS, windowStart int64, dispatch alertDispatch) int {
	lock, held, err := alertstate.Acquire(stateDir, time.UnixMilli(nowMS))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway: alert lock:", err)
		return 1
	}
	if held {
		out.Reason = "another alert run holds the state lock"
		return 0
	}
	defer lock.Release()

	state, err := alertstate.Load(stateDir)
	if err != nil {
		// A state file this run cannot read is not a reason to send a duplicate.
		fmt.Fprintln(os.Stderr, "gateway: alert state:", err)
		return 1
	}
	if state.Has(gateway.RuleString(threshold), windowStart) {
		out.Reason = "this window was already reported"
		return 0
	}

	loaded := settings.NewStore(settingsDir).Load()
	channel, ok := render.ParseChannel(channelName)
	if channelName == "" {
		channel, ok = render.ParseChannel(loaded.RemoteKind)
	}
	if !ok {
		// An unusable channel is a configuration problem, not a quiet decline.
		fmt.Fprintln(os.Stderr, "gateway: unknown notification channel")
		return 2
	}
	presenceSignals := remote.Presence{}
	if presenceMode == "read" {
		presenceSignals = remote.PresenceSignals()
	}
	out.Attempted = true
	delivery := dispatch(
		render.Inputs{AgentID: "gateway-alert", AgentName: "AgentIsland 网关", Kind: out.EventKind, Message: &out.Message},
		loaded.RemotePolicy,
		remote.Channel(channel),
		loaded.RemoteChannels[string(channel)],
		presenceSignals,
	)
	out.Delivery = delivery.Text
	out.DeliveryStatus = delivery.Kind
	out.Delivered = delivery.Kind == remote.ResultAccepted
	switch delivery.Kind {
	case remote.ResultAccepted, remote.ResultUnconfirmed, remote.ResultGated, remote.ResultUnconfigured:
		// Keep the window closed after a gate declines or the remote could have
		// accepted the alert. Only a known failed send leaves it eligible.
		state.Add(gateway.RuleString(threshold), windowStart, nowMS)
		if err := state.Save(stateDir, time.UnixMilli(nowMS)); err != nil {
			fmt.Fprintln(os.Stderr, "gateway: alert state:", err)
			return 1
		}
	default:
		// A failed attempt must not consume the window: the next run may still
		// get it through, and swallowing it would lose the alert entirely.
		return 0
	}
	return 0
}

func encodeAlert(value any) error {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

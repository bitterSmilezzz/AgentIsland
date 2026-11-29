package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/render"
)

// runGatewayAlert previews the notification event for one threshold.
func runGatewayAlert(args []string) int {
	const usage = "usage: agentisland-core gateway alert check --state-dir <dir> --rule <spec>"
	if len(args) == 0 || args[0] != "check" {
		fmt.Fprintln(os.Stderr, usage)
		return 2
	}
	flags := flag.NewFlagSet("gateway alert check", flag.ContinueOnError)
	stateDir := flags.String("state-dir", "", "state directory holding the ledger")
	rule := flags.String("rule", "", "one rule: "+gateway.RuleFormat)
	windowMS := flags.Int64("window-ms", 60_000, "lookback and dedup window in milliseconds")
	nowMS := flags.Int64("now", time.Now().UnixMilli(), "reference time in Unix milliseconds")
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
	threshold, err := gateway.ParseThreshold(*rule)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	threshold.WindowMS = *windowMS
	entries, err := ledger.ReadEntries(filepath.Join(*stateDir, "ledger"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway: read ledger:", err)
		return 1
	}
	var observation gateway.Observation
	for _, entry := range entries {
		if entry.AtMS > *nowMS-*windowMS && entry.AtMS <= *nowMS {
			observation.Add(string(entry.Status), entry.DurationMS, entry.ErrorClass)
		}
	}
	evaluation := threshold.Evaluate(observation)
	out := struct {
		Metric    string           `json:"metric"`
		Value     *float64         `json:"value,omitempty"`
		Limit     float64          `json:"limit"`
		Fired     bool             `json:"fired"`
		Reason    string           `json:"reason,omitempty"`
		EventKind render.EventKind `json:"event_kind,omitempty"`
		Message   string           `json:"message,omitempty"`
		DedupKey  string           `json:"dedup_key,omitempty"`
		Delivered bool             `json:"delivered"`
	}{Metric: evaluation.Metric, Limit: evaluation.Limit, Fired: evaluation.Fired, Reason: evaluation.Reason}
	if evaluation.Measured {
		out.Value = &evaluation.Value
	}
	if evaluation.Fired {
		out.EventKind = gateway.AlertEventKind(evaluation.Metric)
		out.Message = gateway.AlertMessage(gateway.Alert{Metric: evaluation.Metric, Value: evaluation.Value, Limit: evaluation.Limit})
		out.DedupKey = gateway.AlertKey(threshold, *nowMS-*nowMS%*windowMS)
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	return 0
}

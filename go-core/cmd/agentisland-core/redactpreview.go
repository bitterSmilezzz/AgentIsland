package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"

	"agentisland.local/core/gateway/config"
	"agentisland.local/core/redact"
)

// allKinds names every declared category, for the disabled plane: nothing runs,
// so every category leaves in clear and the preview must say so instead of
// looking clean.
func allKinds(policies map[redact.Kind]redact.Policy) []redact.Kind {
	kinds := make([]redact.Kind, 0, len(policies))
	for kind := range policies {
		kinds = append(kinds, kind)
	}
	sort.Slice(kinds, func(i, j int) bool { return kinds[i] < kinds[j] })
	return kinds
}

// runGatewayRedactPreview is the SEC-02 preview surface:
// agentisland-core gateway redact-preview --config <file> [--text <s> | --stdin].
//
// It rewrites a sample exactly as an outbound request would and prints what
// would leave the machine — the rewritten text, the categories that were
// rewritten, and by name the categories the policy leaves in clear. It never
// prints a raw detected value: a preview that echoed the secret would be the
// leak it exists to prevent.
//
// The sample is read from --text, or from stdin when --stdin is given, so a
// caller can pipe a real payload without putting it on a command line.
func runGatewayRedactPreview(args []string) int {
	flags := flag.NewFlagSet("gateway redact-preview", flag.ContinueOnError)
	configPath := flags.String("config", "", "path to gateway config.yaml")
	text := flags.String("text", "", "sample text to rewrite")
	fromStdin := flags.Bool("stdin", false, "read the sample from standard input")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *configPath == "" || flags.NArg() != 0 || (*fromStdin && *text != "") {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway redact-preview --config <file> (--text <sample> | --stdin)")
		return 2
	}
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 2
	}
	sample := *text
	if *fromStdin {
		data, err := os.ReadFile("/dev/stdin")
		if err != nil {
			fmt.Fprintln(os.Stderr, "gateway: read sample:", err)
			return 2
		}
		sample = string(data)
	}
	if sample == "" {
		fmt.Fprintln(os.Stderr, "gateway: the sample is empty; nothing to preview")
		return 2
	}
	// One document shape either way: a consumer must not need two parsers just
	// because the plane happens to be off. A disabled plane is reported as
	// exactly that — every category leaves in clear because nothing runs, which
	// is different from "checked and clean".
	var preview redact.Preview
	if cfg.Redaction.Enabled {
		preview = redact.New(redact.Config{Policies: cfg.Redaction.Policies}).PreviewText(sample)
	} else {
		preview = redact.Preview{Text: sample, InClear: allKinds(cfg.Redaction.Policies)}
	}
	out := struct {
		SchemaVersion int            `json:"schema_version"`
		Enabled       bool           `json:"enabled"`
		Preview       redact.Preview `json:"preview"`
	}{SchemaVersion: 1, Enabled: cfg.Redaction.Enabled, Preview: preview}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	return 0
}

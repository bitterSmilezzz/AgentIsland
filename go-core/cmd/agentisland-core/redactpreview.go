package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"agentisland.local/core/gateway/config"
	"agentisland.local/core/redact"
)

// runGatewayRedactPreview applies the configured policies to a local text sample.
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
		data, err := io.ReadAll(os.Stdin)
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
	preview := redact.PreviewSample(sample, cfg.Redaction.Policies, cfg.Redaction.Enabled)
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

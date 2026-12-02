package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/server"
	"agentisland.local/core/redact"
)

// runGatewayRedactPreview applies the configured policies to a local text sample.
func runGatewayRedactPreview(args []string) int {
	flags := flag.NewFlagSet("gateway redact-preview", flag.ContinueOnError)
	configPath := flags.String("config", "", "path to gateway config.yaml")
	text := flags.String("text", "", "sample text to rewrite")
	fromStdin := flags.Bool("stdin", false, "read the sample from standard input")
	bodyMode := flags.Bool("body", false, "treat the sample as a JSON request body and run the same rewrite the gateway runs")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *configPath == "" || flags.NArg() != 0 || (*fromStdin && *text != "") {
		fmt.Fprintln(os.Stderr, "usage: agentisland-core gateway redact-preview --config <file> (--text <sample> | --stdin) [--body]")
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
	if *bodyMode {
		return runRedactPreviewBody(cfg, sample)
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

// runRedactPreviewBody previews what the gateway would send for a captured
// request body.
//
// It runs the gateway's own rewrite (server.RedactJSON) rather than the generic
// text preview, because the difference is the whole point: the gateway only
// rewrites JSON string values and refuses to touch numbers or keys. A text
// preview of the same bytes could look fine while the real path rejects the
// payload, so this mode is the only place that contract is visible before a
// request is sent.
//
// Two honest limits, stated in the output rather than left to the reader:
//   - placeholders are numbered for this sample only, not for a live session;
//   - the body is previewed in isolation, so it cannot show cross-request
//     restoration or per-conversation whitelists.
func runRedactPreviewBody(cfg config.Config, sample string) int {
	redactor := redact.New(redact.Config{Policies: cfg.Redaction.Policies})
	written, result, err := server.RedactJSON([]byte(sample), redactor)
	type hit struct {
		Kind        redact.Kind `json:"kind"`
		Placeholder string      `json:"placeholder,omitempty"`
		Start       int         `json:"start"`
		End         int         `json:"end"`
	}
	out := struct {
		SchemaVersion int      `json:"schema_version"`
		Enabled       bool     `json:"enabled"`
		BodyRewrite   bool     `json:"body_rewrite"`
		Reason        string   `json:"reason,omitempty"`
		Body          string   `json:"body,omitempty"`
		Total         int      `json:"total"`
		Hits          []hit    `json:"hits"`
		Limits        []string `json:"limits"`
	}{SchemaVersion: 1, Enabled: cfg.Redaction.Enabled, BodyRewrite: true, Hits: []hit{},
		Limits: []string{
			"占位符编号只用于本次样例，不代表真实会话中的编号",
			"只预览这一份请求体：跨请求还原与按会话白名单不在此列",
		}}
	if !cfg.Redaction.Enabled {
		// Off means the payload leaves in clear. Saying "0 rewritten" would read
		// as a clean bill of health, which is exactly the wrong impression.
		out.Reason = "脱敏已停用：请求体会原样出站"
		out.Body = sample
		return writeRedactBody(out)
	}
	if err != nil {
		out.Reason = "请求体不是合法的 JSON，网关会直接拒绝（不会尝试改写）"
		return writeRedactBody(out)
	}
	out.Body = string(written)
	out.Total = len(result.Spans)
	for _, span := range result.Spans {
		out.Hits = append(out.Hits, hit{Kind: span.Kind, Placeholder: span.Placeholder, Start: span.Start, End: span.End})
	}
	return writeRedactBody(out)
}

func writeRedactBody(out any) int {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(out); err != nil {
		fmt.Fprintln(os.Stderr, "gateway:", err)
		return 1
	}
	return 0
}

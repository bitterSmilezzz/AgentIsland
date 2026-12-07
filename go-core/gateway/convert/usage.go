package convert

import (
	"encoding/json"

	"agentisland.local/core/gateway"
)

// ResponseUsage reads the accounting envelope of a non-streaming reply. It is
// separate from the response parser because a native pass-through hands the
// client the original bytes: the gateway still needs the numbers for the
// ledger and for the token budget, and must not rewrite the body to get them.
//
// A reply with no usage reports nil, which the ledger records as "unknown"
// rather than as zero. A reply whose numbers contradict each other also
// reports nil: a budget must not act on arithmetic it cannot verify.
func ResponseUsage(protocol gateway.Protocol, body []byte) *Usage {
	switch protocol {
	case gateway.ProtocolChat:
		var in struct {
			Usage *chatUsage `json:"usage"`
		}
		if json.Unmarshal(body, &in) != nil || in.Usage == nil {
			return nil
		}
		u := in.Usage
		return responseUsageSnapshot(u.Prompt, u.Completion, u.Total, u.PromptDetails.Cached, 0, u.CompletionDetails.Reasoning)
	case gateway.ProtocolMessages:
		var in struct {
			Usage *struct {
				Input      *int `json:"input_tokens"`
				Output     *int `json:"output_tokens"`
				CacheRead  int  `json:"cache_read_input_tokens"`
				CacheWrite int  `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(body, &in) != nil || in.Usage == nil {
			return nil
		}
		u := in.Usage
		if u.Input == nil || u.Output == nil {
			return nil
		}
		// Messages reports uncached input; the neutral form carries the total.
		total := *u.Input + u.CacheRead + u.CacheWrite
		return responseUsageSnapshot(&total, u.Output, nil, u.CacheRead, u.CacheWrite, 0)
	case gateway.ProtocolResponses:
		var in struct {
			Usage *responsesUsage `json:"usage"`
		}
		if json.Unmarshal(body, &in) != nil || in.Usage == nil {
			return nil
		}
		u := in.Usage
		// Responses declares cache writes in input_tokens_details; the streaming
		// path reads the same field (stream_responses.go), so passing 0 here
		// under-reported cache-write input on every non-streaming Responses
		// reply and made the snapshot's cache-write bound unreachable.
		return responseUsageSnapshot(u.Input, u.Output, u.Total, u.InputDetails.Cached, u.InputDetails.CacheWrite, u.OutputDetails.Reasoning)
	case gateway.ProtocolGemini:
		var in struct {
			Usage *geminiUsage `json:"usageMetadata"`
		}
		if json.Unmarshal(body, &in) != nil || in.Usage == nil {
			return nil
		}
		usage, err := in.Usage.streamUsage()
		if err != nil {
			return nil
		}
		return usage
	}
	return nil
}

// responseUsageSnapshot builds the neutral accounting from a reply's counts,
// refusing anything the token budget must not act on.
func responseUsageSnapshot(input, output, total *int, cacheRead, cacheWrite, reasoning int) *Usage {
	if input == nil || output == nil || *input < 0 || *output < 0 {
		return nil
	}
	usage := Usage{
		InputTokens: *input, OutputTokens: *output,
		CachedInputTokens: cacheRead, CacheWriteInputTokens: cacheWrite, ReasoningTokens: reasoning,
	}
	if !validResponsesStreamUsage(usage) {
		return nil
	}
	if total != nil && *total != usage.InputTokens+usage.OutputTokens {
		return nil
	}
	return &usage
}

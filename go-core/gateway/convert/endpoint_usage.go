package convert

import (
	"encoding/json"

	"agentisland.local/core/gateway"
)

// EndpointUsageOf reads the accounting envelope of an endpoint reply.
//
// Absent numbers report nil, which the ledger records as unknown rather than
// as zero. Contradictory numbers report nil too: the budget must not act on
// arithmetic the gateway cannot verify. A reply in a shape this endpoint does
// not declare is never guessed at.
func EndpointUsageOf(kind gateway.EndpointUsageKind, body []byte) *Usage {
	switch kind {
	case gateway.EndpointUsagePrompt:
		// Embeddings report prompt_tokens and total_tokens, with no completion
		// side. The zero output here is a fact of the endpoint shape, not a
		// measurement of work the upstream did not bill.
		var in struct {
			Usage *struct {
				Prompt *int `json:"prompt_tokens"`
				Total  *int `json:"total_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(body, &in) != nil || in.Usage == nil || in.Usage.Prompt == nil {
			return nil
		}
		if *in.Usage.Prompt < 0 {
			return nil
		}
		if in.Usage.Total != nil && *in.Usage.Total != *in.Usage.Prompt {
			return nil
		}
		return &Usage{InputTokens: *in.Usage.Prompt}
	case gateway.EndpointUsageTokens:
		var in struct {
			Usage *struct {
				Input  *int `json:"input_tokens"`
				Output *int `json:"output_tokens"`
				Total  *int `json:"total_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(body, &in) != nil || in.Usage == nil {
			return nil
		}
		return responseUsageSnapshot(in.Usage.Input, in.Usage.Output, in.Usage.Total, 0, 0, 0)
	case gateway.EndpointUsageImages:
		// The count comes from the reply's own data array: that is the number
		// of pictures the upstream actually produced and billed, and it is
		// readable without trusting a usage envelope most image endpoints do
		// not send. A usage envelope, when present, is merged in rather than
		// ignored: providers that bill tokens report them here.
		var in struct {
			Data  []json.RawMessage `json:"data"`
			Usage *struct {
				Input  *int `json:"input_tokens"`
				Output *int `json:"output_tokens"`
				Total  *int `json:"total_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(body, &in) != nil {
			return nil
		}
		images := len(in.Data)
		if images == 0 && in.Usage == nil {
			// Neither a picture nor a usage envelope: this reply states no
			// accounting at all, and reporting zero would claim it measured
			// nothing.
			return nil
		}
		usage := &Usage{Images: images}
		if in.Usage != nil {
			if snapshot := responseUsageSnapshot(in.Usage.Input, in.Usage.Output, in.Usage.Total, 0, 0, 0); snapshot != nil {
				usage.Merge(snapshot)
			}
		}
		return usage
	default:
		return nil
	}
}

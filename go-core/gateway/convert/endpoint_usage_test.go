package convert

import (
	"testing"

	"agentisland.local/core/gateway"
)

// TestEndpointUsagePromptEnvelope pins the embeddings envelope: prompt tokens
// are the whole measurement, and a total that disagrees with them is not a
// reading the budget may act on.
func TestEndpointUsagePromptEnvelope(t *testing.T) {
	cases := []struct {
		name string
		body string
		in   int
		want bool
	}{
		{"plain", `{"usage":{"prompt_tokens":7,"total_tokens":7}}`, 7, true},
		{"total omitted", `{"usage":{"prompt_tokens":4}}`, 4, true},
		{"total disagrees", `{"usage":{"prompt_tokens":4,"total_tokens":9}}`, 0, false},
		{"no envelope", `{"data":[]}`, 0, false},
		{"negative", `{"usage":{"prompt_tokens":-1,"total_tokens":-1}}`, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EndpointUsageOf(gateway.EndpointUsagePrompt, []byte(tc.body))
			if !tc.want {
				if got != nil {
					t.Fatalf("accepted an envelope it cannot verify: %+v", got)
				}
				return
			}
			if got == nil || got.InputTokens != tc.in || got.OutputTokens != 0 {
				t.Fatalf("usage: %+v", got)
			}
		})
	}
}

// TestEndpointUsageTokensEnvelope pins the images envelope: both counts are
// required, so a reply that states only one of them stays unknown instead of
// being completed with a zero.
func TestEndpointUsageTokensEnvelope(t *testing.T) {
	cases := []struct {
		name          string
		body          string
		in, out, want int
		ok            bool
	}{
		{"both", `{"usage":{"input_tokens":11,"output_tokens":5,"total_tokens":16}}`, 11, 5, 16, true},
		{"no total", `{"usage":{"input_tokens":3,"output_tokens":2}}`, 3, 2, 5, true},
		{"output missing", `{"usage":{"input_tokens":3}}`, 0, 0, 0, false},
		{"total disagrees", `{"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":9}}`, 0, 0, 0, false},
		{"no envelope", `{"data":[]}`, 0, 0, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EndpointUsageOf(gateway.EndpointUsageTokens, []byte(tc.body))
			if !tc.ok {
				if got != nil {
					t.Fatalf("accepted an envelope it cannot verify: %+v", got)
				}
				return
			}
			if got == nil || got.InputTokens != tc.in || got.OutputTokens != tc.out {
				t.Fatalf("usage: %+v", got)
			}
		})
	}
}

// TestEndpointUsageNoneReportsNothing pins that a shape with no accounting
// envelope never reports numbers, even when a reply happens to contain a
// usage object the endpoint does not define.
func TestEndpointUsageNoneReportsNothing(t *testing.T) {
	if got := EndpointUsageOf(gateway.EndpointUsageNone, []byte(`{"usage":{"prompt_tokens":7,"total_tokens":7}}`)); got != nil {
		t.Fatalf("invented usage for an endpoint that reports none: %+v", got)
	}
}

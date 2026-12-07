package convert

import (
	"testing"

	"agentisland.local/core/gateway"
)

// Messages reports uncached input; the neutral form carries the total. Getting
// this sum wrong understates every cached request, and a budget then never sees
// the spend it is supposed to stop.
func TestResponseUsageCountsMessagesCacheAsInput(t *testing.T) {
	body := []byte(`{"usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":20}}`)
	usage := ResponseUsage(gateway.ProtocolMessages, body)
	if usage == nil {
		t.Fatal("a valid envelope must be read")
	}
	if usage.InputTokens != 130 {
		t.Fatalf("input must include cache read and write: %d", usage.InputTokens)
	}
	if usage.OutputTokens != 5 || usage.CachedInputTokens != 100 || usage.CacheWriteInputTokens != 20 {
		t.Fatalf("counts: %+v", usage)
	}
}

// A reply whose counters contradict each other is arithmetically impossible;
// the budget must not act on it.
func TestResponseUsageRefusesSelfContradictoryCounts(t *testing.T) {
	cases := []struct{ name, protocol string; body string }{
		{"cache read over input", "chat", `{"usage":{"prompt_tokens":5,"completion_tokens":1,"prompt_tokens_details":{"cached_tokens":9}}}`},
		// Chat has no cache-write field at all, so its 0 is a constant, not a drop.
		{"reasoning over output", "chat", `{"usage":{"prompt_tokens":5,"completion_tokens":2,"completion_tokens_details":{"reasoning_tokens":9}}}`},
		{"negative input", "chat", `{"usage":{"prompt_tokens":-1,"completion_tokens":1}}`},
		{"negative output", "chat", `{"usage":{"prompt_tokens":1,"completion_tokens":-1}}`},
	}
	protocols := map[string]gateway.Protocol{"chat": gateway.ProtocolChat}
	for _, tc := range cases {
		if usage := ResponseUsage(protocols[tc.protocol], []byte(tc.body)); usage != nil {
			t.Errorf("%s: must be refused, got %+v", tc.name, usage)
		}
	}
}

// A missing count is "unknown", not zero: the ledger records it as not
// measured, and a zero would look like a request that consumed nothing.
func TestResponseUsageReportsNothingWhenCountsAreMissing(t *testing.T) {
	cases := []struct {
		name     string
		protocol gateway.Protocol
		body     string
	}{
		{"no usage envelope", gateway.ProtocolChat, `{"choices":[]}`},
		{"null usage", gateway.ProtocolChat, `{"usage":null}`},
		{"messages without output", gateway.ProtocolMessages, `{"usage":{"input_tokens":3}}`},
		{"messages without input", gateway.ProtocolMessages, `{"usage":{"output_tokens":3}}`},
		{"responses without usage", gateway.ProtocolResponses, `{"output":[]}`},
		{"gemini without metadata", gateway.ProtocolGemini, `{"candidates":[]}`},
		{"not json", gateway.ProtocolChat, `nope`},
	}
	for _, tc := range cases {
		if usage := ResponseUsage(tc.protocol, []byte(tc.body)); usage != nil {
			t.Errorf("%s: expected nil (unknown), got %+v", tc.name, usage)
		}
	}
}

// Each protocol spells the same numbers differently; all four must land in the
// same neutral form.
func TestResponseUsageReadsEveryProtocol(t *testing.T) {
	chat := ResponseUsage(gateway.ProtocolChat, []byte(`{"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}`))
	if chat == nil || chat.InputTokens != 7 || chat.OutputTokens != 3 {
		t.Fatalf("chat: %+v", chat)
	}
	messages := ResponseUsage(gateway.ProtocolMessages, []byte(`{"usage":{"input_tokens":7,"output_tokens":3}}`))
	if messages == nil || messages.InputTokens != 7 || messages.OutputTokens != 3 {
		t.Fatalf("messages: %+v", messages)
	}
	responses := ResponseUsage(gateway.ProtocolResponses, []byte(`{"usage":{"input_tokens":7,"output_tokens":3,"total_tokens":10}}`))
	if responses == nil || responses.InputTokens != 7 || responses.OutputTokens != 3 {
		t.Fatalf("responses: %+v", responses)
	}
	gemini := ResponseUsage(gateway.ProtocolGemini, []byte(`{"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":3,"totalTokenCount":10}}`))
	if gemini == nil || gemini.InputTokens != 7 || gemini.OutputTokens != 3 {
		t.Fatalf("gemini: %+v", gemini)
	}
}
// These two rejections happen before the guard under test when a reply states a
// total: the total must disagree with the sum, and a negative count must not be
// rescued by a total that happens to match a wrong sum.
func TestResponseUsageRefusesNumbersTheBudgetCannotTrust(t *testing.T) {
	// total agrees with input+output but input is negative: the reply is still
	// not trustworthy, and the refusal must not come from the total check.
	if usage := ResponseUsage(gateway.ProtocolChat, []byte(`{"usage":{"prompt_tokens":-3,"completion_tokens":10,"total_tokens":7}}`)); usage != nil {
		t.Fatalf("a negative count must be refused: %+v", usage)
	}
	// total disagrees with the sum: the budget must not act on arithmetic it
	// cannot verify, even when both counts look plausible.
	if usage := ResponseUsage(gateway.ProtocolChat, []byte(`{"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":99}}`)); usage != nil {
		t.Fatalf("a contradictory total must be refused: %+v", usage)
	}
}
// Responses declares cache writes in input_tokens_details. The streaming path
// already read that field; the non-streaming path passed a hard-coded 0, so
// every non-streaming Responses reply under-reported cache-write input and the
// snapshot bound on it was unreachable (BUG-053).
func TestResponseUsageCountsResponsesCacheWrite(t *testing.T) {
	usage := ResponseUsage(gateway.ProtocolResponses, []byte(`{"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15,"input_tokens_details":{"cached_tokens":4,"cache_write_tokens":5}}}`))
	if usage == nil {
		t.Fatal("a valid envelope must be read")
	}
	if usage.CachedInputTokens != 4 {
		t.Fatalf("cache read: %+v", usage)
	}
	if usage.CacheWriteInputTokens != 5 {
		t.Fatalf("cache write must survive on the non-streaming path: %+v", usage)
	}
	// The bound is reachable again: a reply whose cache write exceeds what is
	// left of the input is impossible and must be refused.
	bad := ResponseUsage(gateway.ProtocolResponses, []byte(`{"usage":{"input_tokens":5,"output_tokens":1,"total_tokens":6,"input_tokens_details":{"cached_tokens":4,"cache_write_tokens":9}}}`))
	if bad != nil {
		t.Fatalf("an impossible cache write must be refused: %+v", bad)
	}
}

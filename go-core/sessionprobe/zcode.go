package sessionprobe

import (
	"encoding/json"

	"agentisland.local/core/tokens"
)

// ProbeZCode mirrors the Rust ZCode model-io rollout tail probe. Entries older
// than three minutes fall back to the process/file activity signals.
func ProbeZCode(lines []string, path string, nowMS int64) Probe {
	for index := len(lines) - 1; index >= 0; index-- {
		var doc map[string]any
		if json.Unmarshal([]byte(lines[index]), &doc) != nil {
			continue
		}
		response, ok := doc["response"].(map[string]any)
		if !ok {
			continue
		}
		toolCalls, ok := response["toolCalls"].([]any)
		if !ok {
			continue
		}
		completedAt, _ := doc["completedAt"].(string)
		stamp := int64(0)
		if parsed := tokens.ParseISOMillis(completedAt); parsed != nil {
			stamp = *parsed
		}
		fresh := nowMS-stamp < 180_000
		for callIndex := len(toolCalls) - 1; callIndex >= 0; callIndex-- {
			call, _ := toolCalls[callIndex].(map[string]any)
			name, _ := call["name"].(string)
			if name == "" {
				continue
			}
			input, _ := call["input"].(map[string]any)
			action := describeTool(name, input)
			if fresh {
				requestID, _ := doc["requestId"].(string)
				return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, requestID), Message: action}}
			}
			return Probe{}
		}
		if fresh {
			return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "zcode-reasoning"), Message: "正在推理"}}
		}
		return Probe{}
	}
	return Probe{}
}

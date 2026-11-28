package sessionprobe

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

func canonicalUUID(text string) bool {
	if len(text) != 36 || text[8] != '-' || text[13] != '-' || text[18] != '-' || text[23] != '-' {
		return false
	}
	nonZero := false
	for index, character := range text {
		if index == 8 || index == 13 || index == 18 || index == 23 {
			continue
		}
		if !((character >= '0' && character <= '9') || (character >= 'a' && character <= 'f')) {
			return false
		}
		if character != '0' {
			nonZero = true
		}
	}
	return nonZero
}

// ClaudeResultEventRef mirrors task_artifacts::claude_result_signal_key's stable
// event reference: only complete, end-of-turn, main-transcript assistant text
// records qualify, and the key covers the canonical uuid plus the whole message.
func ClaudeResultEventRef(doc map[string]any) (string, bool) {
	if kind, _ := doc["type"].(string); kind != "assistant" {
		return "", false
	}
	sidechains, ok := doc["isSidechain"].(bool)
	if !ok || sidechains {
		return "", false
	}
	uuid, ok := doc["uuid"].(string)
	if !ok || !canonicalUUID(uuid) {
		return "", false
	}
	message, ok := doc["message"].(map[string]any)
	if !ok {
		return "", false
	}
	if role, _ := message["role"].(string); role != "assistant" {
		return "", false
	}
	stop, _ := message["stop_reason"].(string)
	if stop != "end_turn" && stop != "stop_sequence" {
		return "", false
	}
	content, ok := message["content"].([]any)
	if !ok {
		return "", false
	}
	hasText := false
	for _, item := range content {
		block, ok := item.(map[string]any)
		if !ok {
			return "", false
		}
		if kind, _ := block["type"].(string); kind != "text" {
			return "", false
		}
		if text, _ := block["text"].(string); strings.TrimSpace(text) != "" {
			hasText = true
		}
	}
	if !hasText {
		return "", false
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode([]any{uuid, message}); err != nil {
		return "", false
	}
	encoded := bytes.TrimSpace(buffer.Bytes())
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), true
}

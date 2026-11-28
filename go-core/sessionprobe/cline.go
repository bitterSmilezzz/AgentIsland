package sessionprobe

import (
	"encoding/json"
	"strconv"
	"strings"

	"agentisland.local/core/prompts"
)

// ProbeCline mirrors the Rust Cline/Roo ui_messages.json probe: the file is a
// single JSON array and only its last message decides the current state.
func ProbeCline(lines []string, path string) Probe {
	var document any
	if json.Unmarshal([]byte(strings.Join(lines, "")), &document) != nil {
		return Probe{}
	}
	array, ok := document.([]any)
	if !ok || len(array) == 0 {
		return Probe{}
	}
	element, ok := array[len(array)-1].(map[string]any)
	if !ok {
		return Probe{}
	}
	ask, _ := element["ask"].(string)
	say, _ := element["say"].(string)
	text, _ := element["text"].(string)
	if ask == "command" || ask == "tool" || ask == "followup" || ask == "plan_mode_respond" {
		message := "等待你确认"
		if text != "" {
			message = oneLine(text, 80)
		}
		if prompts.KnownPrivate(text) {
			message = "等待你确认"
		}
		key := "cline-msg" + strconv.Itoa(len(array)-1) + "-" + ask + strconv.Itoa(len(message))
		return Probe{Signal: &Signal{Kind: SignalAttention, Fingerprint: fingerprint(path, key), Message: message}}
	}
	if say == "command" || say == "command_output" || say == "tool" {
		action := ""
		if text != "" {
			action = "运行: " + oneLine(text, 72)
		}
		key := say + strconv.Itoa(len(text))
		return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, key), Message: action}}
	}
	if say == "completion_result" {
		key := text
		if runes := []rune(text); len(runes) > 64 {
			key = string(runes[:64])
		}
		return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: fingerprint(path, key)}}
	}
	return Probe{}
}

package sessionprobe

import (
	"encoding/json"
	"strconv"
)

// ProbeCodex mirrors the Rust Codex rollout JSONL tail probe.
func ProbeCodex(lines []string, path string) Probe {
	probe, _ := ProbeCodexSelected(lines, path)
	return probe
}

// ProbeCodexSelected also returns the exact line that supplied the signal, or -1.
func ProbeCodexSelected(lines []string, path string) (Probe, int) {
	decodable := false
	type openCall struct {
		index       int
		name        string
		question    bool
		description string
	}
	open := map[string]openCall{}
	completion := ""
	completionIndex := -1
	hasCompletion := false
	for index, line := range lines {
		var doc map[string]any
		if json.Unmarshal([]byte(line), &doc) != nil {
			continue
		}
		decodable = true
		kind, _ := doc["type"].(string)
		if kind != "response_item" && kind != "event_msg" {
			continue
		}
		payload, _ := doc["payload"].(map[string]any)
		if payload == nil {
			continue
		}
		payloadType, _ := payload["type"].(string)
		switch payloadType {
		case "function_call", "custom_tool_call":
			name, _ := payload["name"].(string)
			if name == "" {
				name = "command"
			}
			args, _ := payload["arguments"].(string)
			if args == "" {
				args, _ = payload["input"].(string)
			}
			id, _ := payload["call_id"].(string)
			if id == "" {
				id = "record-" + strconv.Itoa(index)
			}
			question := name == "request_user_input"
			description := "运行: " + oneLine(name+" "+args, 100)
			if question {
				var input map[string]any
				if json.Unmarshal([]byte(args), &input) == nil {
					if value := questionText(input); value != "" {
						description = value
					} else {
						description = "等待你确认"
					}
				} else {
					description = "等待你确认"
				}
			}
			open[id] = openCall{index: index, name: name, question: question, description: description}
			completion = ""
			hasCompletion = false
		case "function_call_output", "custom_tool_call_output":
			if id, _ := payload["call_id"].(string); id != "" {
				delete(open, id)
			}
		case "task_complete":
			turn, _ := payload["turn_id"].(string)
			if turn == "" {
				turn = line
			}
			completion = fingerprint(path, turn)
			completionIndex = index
			hasCompletion = true
		case "reasoning":
			completion = ""
			hasCompletion = false
		case "message":
			if role, _ := payload["role"].(string); role == "user" {
				completion = ""
				hasCompletion = false
				open = map[string]openCall{}
			}
		}
	}
	if len(open) > 0 {
		newest := openCall{index: -1}
		newestID := ""
		for id, call := range open {
			if call.index > newest.index {
				newest = call
				newestID = id
			}
		}
		fp := fingerprint(path, newestID)
		if newest.question {
			return Probe{Signal: &Signal{Kind: SignalAttention, Fingerprint: fp, Message: newest.description}}, newest.index
		}
		return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fp, Message: newest.description}}, newest.index
	}
	if hasCompletion {
		return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: completion}}, completionIndex
	}
	return Probe{Undecodable: !decodable}, -1
}

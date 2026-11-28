package sessionprobe

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"agentisland.local/core/prompts"
)

const QoderCompletionWindow = 15 * time.Minute

// ProbeQoder interprets the retained JSONL records in transcript order.
func ProbeQoder(lines []string, path string) Probe {
	type toolCall struct {
		id, name string
		input    map[string]any
	}
	var lastRole, lastID, lastAssistantID, stopReason, turnID, humanTurnID string
	var lastHuman, hasAssistant bool
	var calls []toolCall
	answered := make(map[string]bool)
	for _, line := range lines {
		var doc map[string]any
		if json.Unmarshal([]byte(line), &doc) != nil {
			continue
		}
		message, _ := doc["message"].(map[string]any)
		role, ok := message["role"].(string)
		if !ok {
			continue
		}
		lastRole = role
		lastID, _ = message["id"].(string)
		_, lastHuman = doc["humanInput"]
		if id, _ := doc["promptId"].(string); id != "" {
			turnID = id
			if lastHuman {
				humanTurnID = id
			}
		}
		if role == "assistant" {
			hasAssistant = true
			lastAssistantID = lastID
			stopReason, _ = message["stop_reason"].(string)
			calls = calls[:0]
		}
		content, _ := message["content"].([]any)
		for _, value := range content {
			block, _ := value.(map[string]any)
			kind, _ := block["type"].(string)
			switch kind {
			case "tool_use":
				id, _ := block["id"].(string)
				name, named := block["name"].(string)
				if role == "assistant" && id != "" && named {
					input, _ := block["input"].(map[string]any)
					calls = append(calls, toolCall{id: id, name: strings.ToLower(name), input: input})
				}
			case "tool_result":
				if id, _ := block["tool_use_id"].(string); id != "" {
					answered[id] = true
				}
			}
		}
	}
	if !hasAssistant {
		return Probe{}
	}
	if lastRole == "user" && lastHuman {
		id := turnID
		if id == "" {
			id = lastID
		}
		return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "qoder-turn-"+id), Message: "正在处理你的新指令"}}
	}

	var firstPending *toolCall
	for i := range calls {
		call := &calls[i]
		if answered[call.id] {
			continue
		}
		var notice string
		switch call.name {
		case "askuserquestion", "ask_question":
			notice = "等待你回答或选择"
		case "exitplanmode", "exit_plan_mode":
			notice = "等你确认下一步方案"
		}
		if notice != "" {
			return Probe{Signal: &Signal{Kind: SignalAttention, Fingerprint: fingerprint(path, "qoder-"+call.id), Message: notice}}
		}
		if firstPending == nil {
			firstPending = call
		}
	}
	if firstPending != nil {
		call := firstPending
		return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "qoder-"+call.id), Message: qoderAction(call.name, call.input)}}
	}
	if stopReason == "end_turn" || stopReason == "stop_sequence" {
		// A long task may yield multiple assistant messages for the same human turn.
		identity := humanTurnID
		if identity == "" && path != "" {
			identity = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
		if identity == "" {
			identity = turnID
		}
		if identity == "" {
			identity = lastAssistantID
		}
		return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: fingerprint(path, "qoder-"+identity)}}
	}
	return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "qoder-cont-"+lastAssistantID), Message: "继续处理中"}}
}

func qoderAction(name string, input map[string]any) string {
	if prompts.KnownPrivate(name) {
		return "正在执行工具"
	}
	var plain, prefix string
	switch name {
	case "bash":
		plain, prefix = "执行终端命令", "运行"
	case "edit", "write", "multiedit":
		plain, prefix = "修改文件", "修改"
	case "read", "grep", "glob":
		plain, prefix = "读取代码", "读取"
	case "agent":
		plain, prefix = "派生子任务处理中", "子任务"
	case "mcp_call":
		plain, prefix = "调用外部工具", "调用工具"
	default:
		plain, prefix = "正在执行 "+name, name
	}
	secret, _ := input["isSecret"].(bool)
	secretSnake, _ := input["is_secret"].(bool)
	if secret || secretSnake {
		return plain
	}
	for _, key := range []string{"command", "file_path", "path", "pattern", "prompt", "description", "toolName"} {
		if text, _ := input[key].(string); text != "" {
			if prompts.KnownPrivate(text) {
				return plain
			}
			if hint := oneLine(text, 40); hint != "" {
				return prefix + ": " + hint
			}
			return plain
		}
	}
	return plain
}

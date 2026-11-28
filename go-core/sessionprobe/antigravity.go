package sessionprobe

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	// AntigravityActiveWindow is short on purpose: its transcript keeps old
	// lines, so a five-minute-old tool line does not mean it is still running.
	AntigravityActiveWindow    = 5 * time.Minute
	AntigravityCompletedWindow = 15 * time.Minute
)

var antigravityAskTools = map[string]bool{"ask_question": true, "askquestion": true, "ask_user": true}

// ProbeAntigravity reads the tail of an Antigravity transcript. Only the
// state decision is migrated; background tasks and token breakdown are not.
func ProbeAntigravity(lines []string, path string, age time.Duration) Probe {
	type row struct {
		stepIndex int64
		kind      string
		hasCalls  bool
		content   string
		status    string
		thinking  string
		calls     []map[string]any
	}
	rows := make([]row, 0, len(lines))
	for _, raw := range lines {
		var doc map[string]any
		if json.Unmarshal([]byte(raw), &doc) != nil {
			continue
		}
		item := row{}
		item.stepIndex = integer(doc["step_index"])
		item.kind, _ = doc["type"].(string)
		item.content, _ = doc["content"].(string)
		item.status, _ = doc["status"].(string)
		item.thinking, _ = doc["thinking"].(string)
		if list, ok := doc["tool_calls"].([]any); ok {
			item.hasCalls = len(list) > 0
			for _, value := range list {
				call, _ := value.(map[string]any)
				item.calls = append(item.calls, call)
			}
		}
		rows = append(rows, item)
	}
	answered := false
	for _, item := range rows {
		if item.hasCalls && (item.kind == "TOOL_OUTPUT" || item.kind == "SYSTEM_MESSAGE") {
			answered = true
			break
		}
	}
	for index := len(rows) - 1; index >= 0; index-- {
		item := rows[index]
		if len(item.calls) > 0 {
			for _, call := range item.calls {
				name, _ := call["name"].(string)
				if !antigravityAskTools[strings.ToLower(name)] {
					continue
				}
				if answered {
					break
				}
				question := antigravityQuestion(call)
				return Probe{Signal: &Signal{Kind: SignalAttention, Fingerprint: fingerprint(path, "ask-"+itoa(item.stepIndex)), Message: question}}
			}
			if age > AntigravityActiveWindow {
				return Probe{}
			}
			action := antigravityAction(item.calls)
			return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "antigravity-step-"+itoa(item.stepIndex)), Message: action}}
		}
		if item.content != "" || (item.status == "DONE" && item.thinking == "") {
			if age <= AntigravityCompletedWindow {
				return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: fingerprint(path, "antigravity-step-"+itoa(item.stepIndex))}}
			}
			return Probe{}
		}
		if item.thinking != "" {
			if age > AntigravityActiveWindow {
				return Probe{}
			}
			return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "antigravity-step-"+itoa(item.stepIndex)), Message: "思考规划中"}}
		}
		switch item.kind {
		case "USER_INPUT":
			if age > AntigravityActiveWindow {
				return Probe{}
			}
			return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "antigravity-step-"+itoa(item.stepIndex)), Message: "思考规划中"}}
		case "TOOL_OUTPUT":
			if age > AntigravityActiveWindow {
				return Probe{}
			}
			return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "antigravity-step-"+itoa(item.stepIndex)), Message: "处理中"}}
		case "SYSTEM_MESSAGE":
			if age > AntigravityActiveWindow {
				return Probe{}
			}
			return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "antigravity-step-"+itoa(item.stepIndex)), Message: "处理任务结果中"}}
		}
	}
	return Probe{}
}

func antigravityQuestion(call map[string]any) string {
	args, _ := call["args"].(map[string]any)
	raw, _ := args["questions"].(string)
	if raw == "" {
		return "等待你的确认"
	}
	var list []map[string]any
	if json.Unmarshal([]byte(raw), &list) != nil || len(list) == 0 {
		return "等待你的确认"
	}
	question, _ := list[0]["question"].(string)
	if question == "" {
		return "等待你的确认"
	}
	return question
}

func antigravityAction(calls []map[string]any) string {
	first := calls[0]
	args, _ := first["args"].(map[string]any)
	text, _ := args["toolAction"].(string)
	if text == "" {
		text, _ = args["toolSummary"].(string)
	}
	if text != "" {
		return oneLine(text, 100)
	}
	name, _ := first["name"].(string)
	if name == "" {
		return "执行中"
	}
	return name
}

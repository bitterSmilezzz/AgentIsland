package sessionprobe

import (
	"encoding/json"
	"path/filepath"
	"time"
)

const (
	DSHActiveWindow    = 30 * time.Minute
	DSHCompletedWindow = 15 * time.Minute
)

// ProbeDSH reads the projection cache's single JSON document. It intentionally
// does not replay a transcript: rows are already the computed state.
func ProbeDSH(data []byte, path string, age time.Duration) Probe {
	var root map[string]any
	if json.Unmarshal(data, &root) != nil {
		return Probe{Undecodable: true, Health: &ProbeHealth{Failure: "会话文件格式与解析器不匹配", Path: path}}
	}
	record, _ := root["record"].(map[string]any)
	rows, _ := record["rows"].(map[string]any)
	if rows == nil {
		return Probe{}
	}
	raw := func(name string) any {
		object, _ := rows[name].(map[string]any)
		return object["val"]
	}
	approval, _ := raw("approval").(map[string]any)
	toolName, _ := approval["toolName"].(string)
	if id, _ := approval["id"].(string); id != "" {
		if toolName == "" {
			toolName = "操作"
		}
		return Probe{Signal: &Signal{Kind: SignalAttention, Fingerprint: fingerprint(path, id), Message: "等待你批准执行: " + toolName}}
	}
	title, _ := raw("title").(string)
	title = oneLine(title, 26)
	stats, _ := raw("sessionStats").(map[string]any)
	openStep, _ := stats["openStep"].(map[string]any)
	boundary, _ := raw("turnBoundary").(map[string]any)
	_, openTurn := boundary["openTurnStartSeq"]
	isOpen := openTurn || openStep != nil
	step := integer(openStep["step"])
	if step == 0 {
		step = integer(stats["steps"])
	}
	turn := integer(openStep["turn"])
	if turn == 0 {
		turn = integer(stats["lastTurn"])
	}
	if turn == 0 {
		turn = 1
	}
	identity := filepath.Base(path)
	identity = identity[:len(identity)-len(filepath.Ext(identity))]
	if isOpen {
		if age > DSHActiveWindow {
			return Probe{}
		}
		action := "执行任务中"
		if title != "" {
			action = "执行中: " + title
		}
		if step > 0 {
			action += " (第 " + itoa(step) + " 步)"
		}
		return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fingerprint(path, "dsh-"+identity+"-turn"+itoa(turn)), Message: action}}
	}
	if age > DSHCompletedWindow {
		return Probe{}
	}
	steps := integer(stats["steps"])
	return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: fingerprint(path, "dsh-"+identity+"-t"+itoa(turn)+"-s"+itoa(steps))}}
}

func integer(value any) int64 {
	switch number := value.(type) {
	case float64:
		return int64(number)
	case int64:
		return number
	case json.Number:
		result, _ := number.Int64()
		return result
	default:
		return 0
	}
}

func itoa(value int64) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

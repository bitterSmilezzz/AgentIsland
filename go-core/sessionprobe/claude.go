package sessionprobe

import (
	"encoding/json"
	"fmt"
	"strings"

	"agentisland.local/core/prompts"
)

type SignalKind string

const (
	SignalAttention SignalKind = "attention"
	SignalCompleted SignalKind = "completed"
	SignalActive    SignalKind = "active"
)

type Signal struct {
	Kind        SignalKind
	Fingerprint string
	Message     string
}

type ProbeHealth struct {
	Failure    string
	Path       string
	ObservedAt int64
}

type Probe struct {
	Signal        *Signal
	SubagentCount int
	Undecodable   bool
	Health        *ProbeHealth
}

func fingerprint(path, key string) string { return fmt.Sprintf("%x:%x", fnv(path), fnv(key)) }

func fnv(text string) uint64 {
	h := uint64(0xcbf29ce484222325)
	for _, b := range []byte(text) {
		h ^= uint64(b)
		h *= 0x100000001b3
	}
	return h
}

var interruptionPhrases = []string{
	"interrupted by user", "request interrupted", "user interrupted", "turn_aborted",
	"turn aborted", "aborted by user", "cancelled by user", "canceled by user",
	"user cancelled", "user canceled",
}

func isInterruptionNotice(line string) bool {
	if len([]rune(line)) > 400 {
		return false
	}
	lowered := strings.ToLower(line)
	matched := false
	for _, phrase := range interruptionPhrases {
		if strings.Contains(lowered, phrase) {
			matched = true
		}
	}
	if !matched {
		return false
	}
	var doc map[string]any
	if json.Unmarshal([]byte(line), &doc) != nil {
		return false
	}
	if side, _ := doc["isSidechain"].(bool); side {
		return false
	}
	if kind, _ := doc["type"].(string); kind == "user" {
		return true
	}
	message, _ := doc["message"].(map[string]any)
	role, _ := message["role"].(string)
	return role == "user"
}

func tailHasToolResult(lines []string, toolUseID string) bool {
	for index := len(lines) - 1; index >= 0; index-- {
		line := lines[index]
		if !strings.Contains(line, toolUseID) {
			continue
		}
		var doc map[string]any
		if json.Unmarshal([]byte(line), &doc) != nil {
			continue
		}
		if kind, _ := doc["type"].(string); kind != "user" {
			continue
		}
		if side, _ := doc["isSidechain"].(bool); side {
			continue
		}
		message, _ := doc["message"].(map[string]any)
		content, _ := message["content"].([]any)
		for _, item := range content {
			entry, _ := item.(map[string]any)
			if entry["type"] == "tool_result" && entry["tool_use_id"] == toolUseID {
				return true
			}
		}
	}
	return false
}

func oneLine(text string, max int) string {
	folded := strings.NewReplacer("\n", " ", "\r", " ").Replace(text)
	trimmed := strings.TrimSpace(folded)
	runes := []rune(trimmed)
	if len(runes) <= max {
		return trimmed
	}
	return string(runes[:max]) + "..."
}

func describeTool(name string, input map[string]any) string {
	secret, _ := input["isSecret"].(bool)
	if !secret {
		secret, _ = input["is_secret"].(bool)
	}
	get := func(key string) string {
		if secret {
			return ""
		}
		value, _ := input[key].(string)
		return value
	}
	switch name {
	case "Bash", "BashOutput", "KillShell":
		if command := get("command"); command != "" {
			return "运行: " + oneLine(command, 100)
		}
		return "运行: " + name
	case "Edit", "Write", "NotebookEdit", "MultiEdit":
		if file := get("file_path"); file != "" {
			return "正在修改: " + file
		}
		return "正在修改: " + name
	case "Read":
		if file := get("file_path"); file != "" {
			return "正在读取: " + file
		}
		return "正在读取"
	case "Grep", "Glob":
		if pattern := get("pattern"); pattern != "" {
			return "正在搜索: " + pattern
		}
		if query := get("query"); query != "" {
			return "正在搜索: " + query
		}
		return "正在搜索"
	case "Task", "Agent":
		if description := get("description"); description != "" {
			return "子任务: " + description
		}
		return "运行子任务"
	case "WebFetch", "WebSearch":
		if query := get("query"); query != "" {
			return "正在检索: " + oneLine(query, 100)
		}
		if url := get("url"); url != "" {
			return "正在检索: " + oneLine(url, 100)
		}
		return "正在检索"
	case "TodoWrite":
		return "正在更新任务清单"
	default:
		return "正在执行: " + name
	}
}

func questionText(input map[string]any) string {
	secret := func(value any) bool {
		m, _ := value.(map[string]any)
		flag, _ := m["isSecret"].(bool)
		if flag {
			return true
		}
		flag, _ = m["is_secret"].(bool)
		return flag
	}
	if secret(input) {
		return ""
	}
	text := ""
	if questions, ok := input["questions"].([]any); ok {
		for _, item := range questions {
			if secret(item) {
				return ""
			}
			m, _ := item.(map[string]any)
			if q, _ := m["question"].(string); text == "" && strings.TrimSpace(q) != "" {
				text = q
			}
		}
	} else if message, ok := input["message"].(string); ok {
		text = message
	}
	if strings.TrimSpace(text) == "" || prompts.KnownPrivate(text) {
		return ""
	}
	return oneLine(text, 140)
}

// ProbeClaude mirrors the Rust Claude Code JSONL tail probe.
func ProbeClaude(lines []string, path string) Probe {
	probe, _, _ := ProbeClaudeSelected(lines, path)
	return probe
}

// ProbeClaudeSelected returns the selected line and tool block, or -1 for an absent selection.
func ProbeClaudeSelected(lines []string, path string) (Probe, int, int) {
	sidechains := 0
	lastInterruption := -1
	decodable := false
	for index, line := range lines {
		var doc map[string]any
		if json.Unmarshal([]byte(line), &doc) == nil {
			decodable = true
		}
		if isInterruptionNotice(line) {
			lastInterruption = index
		}
	}
	if !decodable {
		return Probe{Undecodable: true}, -1, -1
	}
	for index := len(lines) - 1; index >= 0; index-- {
		if lastInterruption >= 0 && index <= lastInterruption {
			break
		}
		var doc map[string]any
		if json.Unmarshal([]byte(lines[index]), &doc) != nil {
			continue
		}
		if side, _ := doc["isSidechain"].(bool); side {
			sidechains++
			continue
		}
		if kind, _ := doc["type"].(string); kind != "assistant" {
			continue
		}
		message, _ := doc["message"].(map[string]any)
		content, _ := message["content"].([]any)
		var tools []int
		hasText := false
		text := ""
		for block, item := range content {
			entry, _ := item.(map[string]any)
			kind, _ := entry["type"].(string)
			if kind == "tool_use" {
				tools = append(tools, block)
			} else if kind == "text" {
				hasText = true
				if value, ok := entry["text"].(string); ok {
					text += value
				}
			}
		}
		if len(tools) > 0 {
			var pending []int
			for toolIndex := len(tools) - 1; toolIndex >= 0; toolIndex-- {
				block := tools[toolIndex]
				tool, _ := content[block].(map[string]any)
				id, _ := tool["id"].(string)
				if id == "" || len(id) > 256 || strings.ContainsAny(id, "\r\n\t") {
					continue
				}
				if !tailHasToolResult(lines[index+1:], id) {
					pending = append(pending, block)
				}
			}
			chosenBlock := -1
			for _, block := range pending {
				tool, _ := content[block].(map[string]any)
				name, _ := tool["name"].(string)
				if name == "AskUserQuestion" || name == "ExitPlanMode" {
					chosenBlock = block
					break
				}
			}
			if chosenBlock < 0 && len(pending) > 0 {
				chosenBlock = pending[0]
			}
			if chosenBlock >= 0 {
				chosen, _ := content[chosenBlock].(map[string]any)
				id, _ := chosen["id"].(string)
				name, _ := chosen["name"].(string)
				input, _ := chosen["input"].(map[string]any)
				fp := fingerprint(path, id)
				if name == "AskUserQuestion" || name == "ExitPlanMode" {
					question := "请回答问题"
					if name == "ExitPlanMode" {
						question = "请确认实现方案"
					} else if value := questionText(input); value != "" {
						question = value
					}
					return Probe{Signal: &Signal{Kind: SignalAttention, Fingerprint: fp, Message: question}, SubagentCount: sidechains}, index, chosenBlock
				}
				return Probe{Signal: &Signal{Kind: SignalActive, Fingerprint: fp, Message: describeTool(name, input)}, SubagentCount: sidechains}, index, chosenBlock
			}
			continue
		}
		if hasText {
			if ref, ok := ClaudeResultEventRef(doc); ok {
				return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: fingerprint(path, ref)}, SubagentCount: sidechains}, index, -1
			}
			key := text
			if runes := []rune(text); len(runes) > 64 {
				key = string(runes[:64])
			}
			return Probe{Signal: &Signal{Kind: SignalCompleted, Fingerprint: fingerprint(path, key)}, SubagentCount: sidechains}, index, -1
		}
	}
	return Probe{SubagentCount: sidechains}, -1, -1
}

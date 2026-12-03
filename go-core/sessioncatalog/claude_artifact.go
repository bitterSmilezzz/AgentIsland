package sessioncatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"agentisland.local/core/sessionprobe"
	"agentisland.local/core/tasks"
)

// ReadClaudeArtifact reads the exact event referenced by a historical run.
// Plans are available only when the matching tool call contains inline text.
func ReadClaudeArtifact(ctx context.Context, home string, source tasks.Source, eventRef, kind string, nowMS int64) tasks.Content {
	if home == "" || source.AgentID != "claude" || (kind != "result_review" && kind != "plan_approval" && kind != "answer") {
		return unavailableArtifact("来源事件正文未接入，请在来源工具中查看。", nowMS)
	}
	roots := []root{{profile: profileByID("claude"), path: filepath.Join(home, "projects")}}
	return readSourceArtifact(ctx, roots, source, nowMS, func(line []byte, sessionID string) (string, bool, bool) {
		return claudeArtifactText(line, sessionID, eventRef, kind)
	})
}

func claudeArtifactText(line []byte, sessionID, eventRef, kind string) (string, bool, bool) {
	if !utf8.Valid(line) {
		return "", false, false
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	if decoder.Decode(&doc) != nil || decoder.Decode(&struct{}{}) != io.EOF || doc["type"] != "assistant" || doc["isSidechain"] != false {
		return "", false, false
	}
	if value, present := doc["sessionId"]; present && value != sessionID {
		return "", false, false
	}
	message, _ := doc["message"].(map[string]any)
	blocks, _ := message["content"].([]any)
	if message["role"] != "assistant" {
		return "", false, false
	}
	secret := artifactPrivate(doc) || artifactPrivate(message)
	if kind == "result_review" {
		ref, ok := sessionprobe.ClaudeResultEventRef(doc)
		if !ok || ref != eventRef {
			return "", false, false
		}
		var body strings.Builder
		for _, item := range blocks {
			block, _ := item.(map[string]any)
			part, ok := block["text"].(string)
			if !ok {
				return "", false, false
			}
			body.WriteString(part)
			secret = secret || artifactPrivate(block)
		}
		return body.String(), secret, true
	}

	name := "AskUserQuestion"
	if kind == "plan_approval" {
		name = "ExitPlanMode"
	}
	for _, item := range blocks {
		tool, _ := item.(map[string]any)
		if tool["type"] != "tool_use" || tool["name"] != name || !validArtifactEventID(tool["id"]) || hashArtifactJSON(tool) != eventRef {
			continue
		}
		input, _ := tool["input"].(map[string]any)
		secret = secret || artifactPrivate(tool) || artifactPrivate(input)
		if kind == "plan_approval" {
			plan, _ := input["plan"].(string)
			return plan, secret, strings.TrimSpace(plan) != ""
		}
		text, private, ok := renderArtifactQuestions(input, 4, true)
		return text, secret || private, ok
	}
	return "", false, false
}

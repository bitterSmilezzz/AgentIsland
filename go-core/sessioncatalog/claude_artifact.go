package sessioncatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agentisland.local/core/sessionprobe"
	"agentisland.local/core/tasks"
)

// ReadClaudeArtifact reads the exact event referenced by a historical run.
// Plans are available only when the matching tool call contains inline text.
// ReadClaudeArtifact reads an inline body or an unexpired captured plan.
func ReadClaudeArtifact(ctx context.Context, home string, source tasks.Source, eventRef, kind string, nowMS int64, capture ClaudeCapture) tasks.Content {
	if home == "" || source.AgentID != "claude" || (kind != "result_review" && kind != "plan_approval" && kind != "answer") {
		return unavailableArtifact("来源事件正文未接入，请在来源工具中查看。", nowMS)
	}
	roots := []root{claudeProjects(home)}
	return readSourceArtifact(ctx, roots, source, nowMS, func(line []byte, sessionID, sourcePath string) (string, bool, uint64, bool) {
		// The capture deadline is judged against the caller's clock, so a
		// revalidation cannot read stale text under a skewed wall clock.
		return claudeArtifactBody(line, sessionID, eventRef, kind, capture, time.UnixMilli(nowMS), sourcePath)
	})
}

func claudeProjects(home string) root {
	return root{profile: profileByID("claude"), path: filepath.Join(home, "projects")}
}

// ObserveClaudeArtifact binds only an exact main-session selection from the
// configured projects directory. An explicit gate can exist without a body.
// ClaudeCaptureBinder binds a captured body to the exact selected event.
type ClaudeCaptureBinder func(path string, document map[string]any, tool map[string]any, now time.Time) (string, bool)

// ClaudeCapture reads an already bound body with its remaining validity.
type ClaudeCapture func(path string, document map[string]any, tool map[string]any, reference string, now time.Time) (string, uint64, bool)

func ObserveClaudeArtifact(home, path string, now time.Time, window time.Duration) (tasks.ObservedChoice, bool) {
	return ObserveClaudeArtifactWithCapture(home, path, now, window, nil)
}

func ObserveClaudeArtifactWithCapture(home, path string, now time.Time, window time.Duration, bind ClaudeCaptureBinder) (tasks.ObservedChoice, bool) {
	if home == "" || path == "" {
		return tasks.ObservedChoice{}, false
	}
	base := claudeProjects(home)
	parents, err := directoryChain(base.path, path)
	if err != nil || len(parents) != 2 {
		return tasks.ObservedChoice{}, false
	}
	entries := make(map[string]entry, 1)
	classify(base, path, parents[0], len(parents), &Gaps{}, entries)
	selected, ok := entries[hashString(path)]
	if !ok {
		return tasks.ObservedChoice{}, false
	}
	tail, modified, err := readBoundArtifactTail(selected)
	if err != nil || now.Before(modified) || now.Sub(modified) > window {
		return tasks.ObservedChoice{}, false
	}
	lines := strings.Split(string(tail), "\n")
	if len(lines) > 400 {
		lines = lines[len(lines)-400:]
	}
	var mainLines []string
	for _, line := range lines {
		doc := decodeClaudeArtifactDoc([]byte(line))
		if doc["isSidechain"] == false && doc["sessionId"] == selected.item.Identifier {
			mainLines = append(mainLines, line)
		}
	}
	probe, line, block := sessionprobe.ProbeClaudeSelected(mainLines, path)
	if probe.Signal == nil || line < 0 {
		return tasks.ObservedChoice{}, false
	}
	for _, later := range mainLines[line+1:] {
		if claudeStartsAnotherTurn(decodeClaudeArtifactDoc([]byte(later))) {
			return tasks.ObservedChoice{}, false
		}
	}
	record := []byte(mainLines[line])
	doc := decodeClaudeArtifactDoc(record)
	message, _ := doc["message"].(map[string]any)
	if message["role"] != "assistant" {
		return tasks.ObservedChoice{}, false
	}
	var id, kind, ref string
	switch probe.Signal.Kind {
	case sessionprobe.SignalCompleted:
		id, _ = doc["uuid"].(string)
		kind = "result_review"
		var complete bool
		ref, complete = sessionprobe.ClaudeResultEventRef(doc)
		if !complete {
			return tasks.ObservedChoice{}, false
		}
		if _, _, _, valid := claudeArtifactBody(record, selected.item.Identifier, ref, kind, nil, now, path); !valid {
			return tasks.ObservedChoice{}, false
		}
	case sessionprobe.SignalAttention:
		content, _ := message["content"].([]any)
		if block < 0 || block >= len(content) {
			return tasks.ObservedChoice{}, false
		}
		tool, _ := content[block].(map[string]any)
		id, _ = tool["id"].(string)
		if !validArtifactEventID(id) {
			return tasks.ObservedChoice{}, false
		}
		switch tool["name"] {
		case "AskUserQuestion":
			kind = "answer"
		case "ExitPlanMode":
			kind = "plan_approval"
		default:
			return tasks.ObservedChoice{}, false
		}
		candidate := hashArtifactJSON(tool)
		if _, _, _, valid := claudeArtifactBody(record, selected.item.Identifier, candidate, kind, nil, now, path); valid {
			ref = candidate
		} else if kind == "plan_approval" && bind != nil {
			if captured, ok := bind(path, doc, tool, now); ok {
				ref = captured
			}
		} else if kind == "plan_approval" {
			// The gate stays explicit; without a body it carries no reference.
		}
	default:
		return tasks.ObservedChoice{}, false
	}
	choice, ok := tasks.ObserveSession(base.profile, path, "", nil, tasks.SessionSignal{
		Kind: string(probe.Signal.Kind), Fingerprint: kind + ":" + id,
	})
	if !ok || !sameSource(choice.Source, selected.item.Source) {
		return tasks.ObservedChoice{}, false
	}
	if probe.Signal.Kind == sessionprobe.SignalAttention {
		choice.Observation.Kind = &kind
	}
	if ref != "" {
		choice.Observation.Artifact = &tasks.ArtifactEvidence{EventRef: ref, Kind: kind}
	}
	return choice, true
}

func claudeStartsAnotherTurn(doc map[string]any) bool {
	if doc["type"] != "user" {
		return false
	}
	message, _ := doc["message"].(map[string]any)
	blocks, ok := message["content"].([]any)
	if !ok || len(blocks) == 0 {
		return true
	}
	for _, item := range blocks {
		block, _ := item.(map[string]any)
		if block["type"] != "tool_result" {
			return true
		}
	}
	return false
}

func decodeClaudeArtifactDoc(line []byte) map[string]any {
	if !utf8.Valid(line) {
		return nil
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	if decoder.Decode(&doc) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return nil
	}
	return doc
}

func claudeArtifactText(line []byte, sessionID, eventRef, kind string) (string, bool, bool) {
	text, secret, _, found := claudeArtifactBody(line, sessionID, eventRef, kind, nil, time.Now(), "")
	return text, secret, found
}

func claudeArtifactBody(line []byte, sessionID, eventRef, kind string, capture ClaudeCapture, now time.Time, sourcePath string) (string, bool, uint64, bool) {
	doc := decodeClaudeArtifactDoc(line)
	if doc["type"] != "assistant" || doc["isSidechain"] != false {
		return "", false, 0, false
	}
	if value, present := doc["sessionId"]; present && value != sessionID {
		return "", false, 0, false
	}

	message, _ := doc["message"].(map[string]any)
	blocks, _ := message["content"].([]any)
	if message["role"] != "assistant" {
		return "", false, 0, false
	}
	secret := artifactPrivate(doc) || artifactPrivate(message)
	if kind == "result_review" {
		ref, ok := sessionprobe.ClaudeResultEventRef(doc)
		if !ok || ref != eventRef {
			return "", false, 0, false
		}
		var body strings.Builder
		for _, item := range blocks {
			block, _ := item.(map[string]any)
			part, ok := block["text"].(string)
			if !ok {
				return "", false, 0, false
			}
			body.WriteString(part)
			secret = secret || artifactPrivate(block)
		}
		return body.String(), secret, 0, true
	}

	name := "AskUserQuestion"
	if kind == "plan_approval" {
		name = "ExitPlanMode"
	}
	for _, item := range blocks {
		tool, _ := item.(map[string]any)
		if tool["type"] != "tool_use" || tool["name"] != name || !validArtifactEventID(tool["id"]) {
			continue
		}
		input, _ := tool["input"].(map[string]any)
		inline := hashArtifactJSON(tool) == eventRef
		secret = secret || artifactPrivate(tool) || artifactPrivate(input)
		if kind == "plan_approval" {
			if inline {
				if plan, _ := input["plan"].(string); strings.TrimSpace(plan) != "" {
					return plan, secret, 0, true
				}
			}
			if capture != nil {
				if body, remaining, ok := capture(sourcePath, doc, tool, eventRef, now); ok {
					return body, secret, remaining, true
				}
			}
			continue
		}
		if !inline {
			continue
		}
		text, private, ok := renderArtifactQuestions(input, 4, true)
		return text, secret || private, 0, ok
	}
	return "", false, 0, false
}

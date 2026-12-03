package sessioncatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"agentisland.local/core/prompts"
	"agentisland.local/core/sessionprobe"
	"agentisland.local/core/tasks"
)

const (
	artifactSearchEntries = 10_000
	artifactSearchDepth   = 5
	artifactTailBytes     = 256 * 1024
	artifactBodyBytes     = 64 * 1024
)

// ReadCodexArtifact reads an already bound event from the configured Codex roots.
func ReadCodexArtifact(ctx context.Context, codexHome string, source tasks.Source, eventRef, kind string, nowMS int64) tasks.Content {
	if codexHome == "" || source.AgentID != "codex" || (kind != "answer" && kind != "result_review") {
		return unavailableArtifact("来源事件正文未接入，请在来源工具中查看。", nowMS)
	}
	return readSourceArtifact(ctx, Roots(codexHome, ""), source, nowMS, func(line []byte, _ string, _ string) (string, bool, uint64, bool) {
		record := parseCodexArtifact(line)
		return record.text, record.secret, 0, record.ref == eventRef && record.kind == kind
	})
}

func unavailableArtifact(notice string, nowMS int64) tasks.Content {
	return tasks.Content{Notice: notice, ReadAtMS: nowMS}
}

// readSourceArtifact keeps all filesystem trust checks shared. The matcher is
// responsible for the tool's event version, kind and explicit privacy fields.
func readSourceArtifact(ctx context.Context, roots []root, source tasks.Source, nowMS int64, match func([]byte, string, string) (string, bool, uint64, bool)) tasks.Content {
	selected, ok := findArtifactSource(ctx, roots, source)
	if !ok {
		return unavailableArtifact("来源文件未找到或查找范围已用尽，请打开来源。", nowMS)
	}
	tail, _, err := readBoundArtifactTail(selected)
	if err != nil {
		return unavailableArtifact(err.Error(), nowMS)
	}
	for len(tail) > 0 && ctx.Err() == nil {
		cut := bytes.LastIndexByte(tail, '\n')
		line := tail[cut+1:]
		tail = tail[:max(cut, 0)]
		text, secret, remaining, found := match(line, selected.item.Identifier, selected.path)
		if !found {
			continue
		}
		if secret || prompts.KnownPrivate(text) {
			return unavailableArtifact("内容涉及私密输入或凭据，请在来源工具中查看。", nowMS)
		}
		if len(text) > artifactBodyBytes {
			return unavailableArtifact("内容超过显示范围，请在来源工具中查看。", nowMS)
		}
		content := tasks.Content{Available: true, Text: &text, Notice: "来源记录 · 只读查看。", ReadAtMS: nowMS}
		if remaining > 0 {
			content.TransientValidForMS = &remaining
			content.Notice = "来源方案 · 只读，正文临时保留，打开不会批准。"
		}
		return content
	}
	return unavailableArtifact("对应版本未在可读范围内，可能已变更或移出尾窗；请打开来源。", nowMS)
}

func readBoundArtifactTail(selected entry) ([]byte, time.Time, error) {
	file, err := openNoFollow(selected.path)
	if err != nil {
		return nil, time.Time{}, errors.New("来源文件已变化或不可读，请打开来源。")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(info, selected.file) || !sameDirectories(selected.root, selected.path, selected.directories) {
		return nil, time.Time{}, errors.New("来源文件已变化或不可读，请打开来源。")
	}
	identifier, err := recordHeader(file, selected.item.Source.AgentID)
	if err != nil || identifier != selected.item.Identifier {
		return nil, time.Time{}, errors.New("来源文件已变化或不可读，请打开来源。")
	}
	start := max(0, info.Size()-artifactTailBytes-1)
	tail, err := io.ReadAll(io.NewSectionReader(file, start, info.Size()-start))
	if err != nil {
		return nil, time.Time{}, errors.New("来源记录无法读取，请打开来源。")
	}
	if info.Size() > artifactTailBytes {
		if boundary := bytes.IndexByte(tail, '\n'); boundary >= 0 {
			tail = tail[boundary+1:]
		} else {
			tail = nil
		}
	}
	// Leave an append in progress for the next read.
	if last := bytes.LastIndexByte(tail, '\n'); last >= 0 {
		tail = tail[:last]
	} else {
		tail = nil
	}
	current, err := os.Lstat(selected.path)
	if err != nil || !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) || !sameDirectories(selected.root, selected.path, selected.directories) {
		return nil, time.Time{}, errors.New("来源文件已变化或不可读，请打开来源。")
	}
	return tail, info.ModTime(), nil
}

func findArtifactSource(ctx context.Context, roots []root, source tasks.Source) (entry, bool) {
	remaining := artifactSearchEntries
	for _, base := range roots {
		if base.profile.ID != source.AgentID {
			continue
		}
		info, err := os.Lstat(base.path)
		if err != nil || !info.IsDir() {
			continue
		}
		handle, err := os.OpenRoot(base.path)
		if err != nil {
			continue
		}
		actual, err := handle.Stat(".")
		var matched string
		if err == nil && os.SameFile(info, actual) {
			matched = findArtifactPath(ctx, handle, base.path, ".", source.SessionID, artifactSearchDepth, &remaining)
		}
		handle.Close()
		if matched == "" {
			continue
		}
		parents, err := directoryChain(base.path, matched)
		if err != nil {
			return entry{}, false
		}
		entries := make(map[string]entry, 1)
		classify(base, matched, info, len(parents), &Gaps{}, entries)
		selected, ok := entries[source.SessionID]
		return selected, ok && sameSource(selected.item.Source, source)
	}
	return entry{}, false
}

func findArtifactPath(ctx context.Context, root *os.Root, absolute, relative, id string, depth int, remaining *int) string {
	if depth == 0 || *remaining <= 0 || ctx.Err() != nil {
		return ""
	}
	directory, err := root.Open(relative)
	if err != nil {
		return ""
	}
	defer directory.Close()
	for *remaining > 0 && ctx.Err() == nil {
		entries, err := directory.ReadDir(min(*remaining, 128))
		for _, item := range entries {
			*remaining -= 1
			next := filepath.Join(relative, item.Name())
			if item.IsDir() {
				if found := findArtifactPath(ctx, root, absolute, next, id, depth-1, remaining); found != "" {
					return found
				}
			} else if item.Type().IsRegular() && filepath.Ext(next) == ".jsonl" {
				path := filepath.Join(absolute, next)
				if hashString(path) == id {
					return path
				}
			}
			if *remaining <= 0 || ctx.Err() != nil {
				return ""
			}
		}
		if err != nil || len(entries) == 0 {
			return ""
		}
	}
	return ""
}

// ObserveCodexArtifact revalidates the selected live transcript, then pairs
// the parser’s semantic signal with the precise content version for that event.
func ObserveCodexArtifact(codexHome, path string, now time.Time, window time.Duration) (tasks.ObservedChoice, bool) {
	if codexHome == "" || path == "" {
		return tasks.ObservedChoice{}, false
	}
	base := Roots(codexHome, "")[0]
	parents, err := directoryChain(base.path, path)
	if err != nil || len(parents) > artifactSearchDepth {
		return tasks.ObservedChoice{}, false
	}
	entries := make(map[string]entry, 1)
	classify(base, path, parents[0], 0, &Gaps{}, entries)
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
	probe, line := sessionprobe.ProbeCodexSelected(lines, path)
	if probe.Signal == nil || line < 0 {
		return tasks.ObservedChoice{}, false
	}
	record := parseCodexArtifact([]byte(lines[line]))
	if (probe.Signal.Kind != sessionprobe.SignalAttention || record.kind != "answer") &&
		(probe.Signal.Kind != sessionprobe.SignalCompleted || record.kind != "result_review") {
		return tasks.ObservedChoice{}, false
	}
	choice, ok := tasks.ObserveSession(base.profile, path, "", nil, tasks.SessionSignal{
		Kind: string(probe.Signal.Kind), Fingerprint: probe.Signal.Fingerprint,
	})
	if !ok || !sameSource(choice.Source, selected.item.Source) {
		return tasks.ObservedChoice{}, false
	}
	choice.Observation.Artifact = &tasks.ArtifactEvidence{EventRef: record.ref, Kind: record.kind}
	return choice, true
}

// Historical Codex event references hash the canonical JSON payload. The ID
// remains separate so a body rewrite cannot be mistaken for a new event.
type codexArtifactRecord struct {
	id, kind, ref, text string
	secret              bool
}

func parseCodexArtifact(line []byte) codexArtifactRecord {
	if !utf8.Valid(line) {
		return codexArtifactRecord{}
	}
	var doc struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	if decoder.Decode(&doc) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return codexArtifactRecord{}
	}
	record := codexArtifactRecord{secret: artifactPrivate(doc.Payload)}
	switch {
	case doc.Type == "response_item" && doc.Payload["type"] == "function_call" && doc.Payload["name"] == "request_user_input":
		record.kind = "answer"
		record.id, _ = doc.Payload["call_id"].(string)
		input, _ := doc.Payload["arguments"].(string)
		text, secret, found := codexQuestionText(input)
		if !found {
			return codexArtifactRecord{}
		}
		record.text, record.secret = text, record.secret || secret
	case doc.Type == "event_msg" && doc.Payload["type"] == "task_complete" && doc.Payload["error"] == nil:
		record.kind = "result_review"
		record.id, _ = doc.Payload["turn_id"].(string)
		record.text, _ = doc.Payload["last_agent_message"].(string)
	default:
		return codexArtifactRecord{}
	}
	if !validArtifactEventID(record.id) || strings.TrimSpace(record.text) == "" {
		return codexArtifactRecord{}
	}
	record.ref = hashArtifactJSON(doc.Payload)
	return record
}

func hashArtifactJSON(value any) string {
	var key bytes.Buffer
	encoder := json.NewEncoder(&key)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(value) != nil {
		return ""
	}
	return hashString(strings.TrimSuffix(key.String(), "\n"))
}

func validArtifactEventID(value any) bool {
	id, ok := value.(string)
	return ok && id != "" && len(id) <= 256 && !strings.ContainsFunc(id, unicode.IsControl)
}

func artifactPrivate(fields map[string]any) bool {
	for _, key := range []string{"isSecret", "is_secret"} {
		if flag, present := fields[key]; present && flag != false {
			return true
		}
	}
	return false
}

func codexQuestionText(input string) (string, bool, bool) {
	var arguments map[string]any
	if json.Unmarshal([]byte(input), &arguments) != nil {
		return "", false, false
	}
	return renderArtifactQuestions(arguments, 10, false)
}

func renderArtifactQuestions(arguments map[string]any, maxQuestions int, claude bool) (string, bool, bool) {
	questions, ok := arguments["questions"].([]any)
	if !ok || len(questions) == 0 || len(questions) > maxQuestions {
		return "", false, false
	}
	var body strings.Builder
	secret := artifactPrivate(arguments)
	for _, item := range questions {
		question, ok := item.(map[string]any)
		if !ok {
			return "", false, false
		}
		text, ok := question["question"].(string)
		if !ok || strings.TrimSpace(text) == "" {
			return "", false, false
		}
		secret = secret || artifactPrivate(question)
		body.WriteString(text)
		body.WriteByte('\n')
		if claude && question["multiSelect"] == true {
			body.WriteString("可多选\n")
		}
		options, hasOptions := question["options"].([]any)
		if (claude && !hasOptions) || len(options) > 20 {
			return "", false, false
		}
		for _, item := range options {
			option, ok := item.(map[string]any)
			if !ok {
				return "", false, false
			}
			label, ok := option["label"].(string)
			if !ok {
				return "", false, false
			}
			secret = secret || artifactPrivate(option)
			body.WriteString("• ")
			body.WriteString(label)
			if description, _ := option["description"].(string); description != "" {
				body.WriteString(" — ")
				body.WriteString(description)
			}
			body.WriteByte('\n')
		}
		body.WriteByte('\n')
	}
	return strings.TrimRightFunc(body.String(), unicode.IsSpace), secret, true
}

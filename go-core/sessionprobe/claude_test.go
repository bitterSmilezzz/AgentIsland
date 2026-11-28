package sessionprobe

import (
	"encoding/json"
	"strings"
	"testing"
)

func lines(values ...string) []string { return values }

func TestAttentionOnPendingQuestion(t *testing.T) {
	probe := ProbeClaude(lines("{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"AskUserQuestion\",\"input\":{\"questions\":[{\"question\":\"选 A 还是 B？\"}]}}]}}"), "/tmp/session.jsonl")
	if probe.Signal == nil || probe.Signal.Kind != SignalAttention {
		t.Fatalf("probe: %+v", probe)
	}
	if probe.Signal.Message != "选 A 还是 B？" {
		t.Fatalf("message: %s", probe.Signal.Message)
	}
	if !strings.Contains(probe.Signal.Fingerprint, ":") {
		t.Fatalf("fingerprint: %s", probe.Signal.Fingerprint)
	}
}

func TestToolResultResolvesCall(t *testing.T) {
	probe := ProbeClaude(lines("{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"Bash\",\"input\":{\"command\":\"ls -la\"}}]}}", "{\"type\":\"user\",\"message\":{\"content\":[{\"type\":\"tool_result\",\"tool_use_id\":\"toolu_1\",\"content\":\"ok\"}]}}"), "/tmp/session.jsonl")
	if probe.Signal != nil {
		t.Fatalf("resolved call must not stay active: %+v", probe.Signal)
	}
}

func TestActiveToolDescribesAction(t *testing.T) {
	probe := ProbeClaude(lines("{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"Edit\",\"input\":{\"file_path\":\"src/main.rs\"}}]}}"), "/tmp/session.jsonl")
	if probe.Signal == nil || probe.Signal.Kind != SignalActive || probe.Signal.Message != "正在修改: src/main.rs" {
		t.Fatalf("probe: %+v", probe)
	}
}

func TestCompletedAfterText(t *testing.T) {
	probe := ProbeClaude(lines("{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"text\",\"text\":\"done\"}]}}"), "/tmp/session.jsonl")
	if probe.Signal == nil || probe.Signal.Kind != SignalCompleted {
		t.Fatalf("probe: %+v", probe)
	}
}

func TestInterruptionStopsEarlierCall(t *testing.T) {
	probe := ProbeClaude(lines("{\"type\":\"assistant\",\"message\":{\"content\":[{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"Bash\",\"input\":{\"command\":\"ls -la\"}}]}}", "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":[{\"type\":\"text\",\"text\":\"interrupted by user\"}]}}"), "/tmp/session.jsonl")
	if probe.Signal != nil {
		t.Fatalf("interrupted call must not stay active: %+v", probe.Signal)
	}
}

func TestUndecodableLines(t *testing.T) {
	probe := ProbeClaude(lines("not json", "also not json"), "/tmp/session.jsonl")
	if !probe.Undecodable {
		t.Fatalf("probe: %+v", probe)
	}
}
func TestClaudeCompletionUsesArtifactKey(t *testing.T) {
	doc := map[string]any{
		"type":        "assistant",
		"uuid":        "123e4567-e89b-12d3-a456-426614174000",
		"isSidechain": false,
		"message": map[string]any{
			"role":        "assistant",
			"stop_reason": "end_turn",
			"content":     []any{map[string]any{"type": "text", "text": "done"}},
		},
	}
	line, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	ref, ok := ClaudeResultEventRef(doc)
	if !ok {
		t.Fatal("fixture key rejected")
	}
	probe := ProbeClaude([]string{string(line)}, "/tmp/session.jsonl")
	want := fingerprint("/tmp/session.jsonl", ref)
	if probe.Signal == nil || probe.Signal.Kind != SignalCompleted || probe.Signal.Fingerprint != want {
		t.Fatalf("probe: %+v want %s", probe, want)
	}
}

func TestQuestionTextSkipsPrivateInput(t *testing.T) {
	for _, input := range []map[string]any{
		{"message": "password: example-value"},
		{"questions": []any{
			map[string]any{"question": "first question"},
			map[string]any{"question": "second question", "isSecret": true},
		}},
	} {
		if questionText(input) != "" {
			t.Fatal("private question text escaped filtering")
		}
	}
}

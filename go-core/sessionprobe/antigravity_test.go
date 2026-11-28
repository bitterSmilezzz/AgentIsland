package sessionprobe

import (
	"testing"
	"time"
)

func antigravityProbe(lines []string, age time.Duration) Probe {
	return ProbeAntigravity(lines, "/tmp/x.jsonl", age)
}

func TestAntigravityUnansweredQuestionCarriesItsText(t *testing.T) {
	lines := []string{"{\"step_index\": 7, \"type\": \"ASSISTANT\", \"tool_calls\": [{\"name\": \"ask_question\", \"args\": {\"questions\": \"[{\\\"question\\\": \\\"\u8981\u4e0d\u8981\u7ee7\u7eed\uff1f\\\"}]\"}}]}"}
	probe := antigravityProbe(lines, time.Minute)
	if probe.Signal == nil || probe.Signal.Kind != SignalAttention || probe.Signal.Message != "要不要继续？" {
		t.Fatalf("attention signal: %+v", probe.Signal)
	}
}

func TestAntigravityOldToolLineIsNotStillRunning(t *testing.T) {
	lines := []string{"{\"step_index\": 7, \"type\": \"ASSISTANT\", \"tool_calls\": [{\"name\": \"run_terminal\", \"args\": {\"toolAction\": \"npm test\"}}]}"}
	if probe := antigravityProbe(lines, time.Minute); probe.Signal == nil || probe.Signal.Kind != SignalActive || probe.Signal.Message != "npm test" {
		t.Fatalf("fresh tool call: %+v", probe.Signal)
	}
	if probe := antigravityProbe(lines, 6*time.Minute); probe.Signal != nil {
		t.Fatalf("stale tool call still reported: %+v", probe.Signal)
	}
}

func TestAntigravityFinalAnswerCompletesThenGoesStale(t *testing.T) {
	lines := []string{"{\"step_index\": 9, \"type\": \"ASSISTANT\", \"content\": \"\u6539\u597d\u4e86\"}"}
	if probe := antigravityProbe(lines, 10*time.Minute); probe.Signal == nil || probe.Signal.Kind != SignalCompleted {
		t.Fatalf("completion: %+v", probe.Signal)
	}
	if probe := antigravityProbe(lines, 16*time.Minute); probe.Signal != nil {
		t.Fatalf("stale completion: %+v", probe.Signal)
	}
}

func TestAntigravityDoneWithThinkingIsNotComplete(t *testing.T) {
	lines := []string{"{\"step_index\": 9, \"type\": \"ASSISTANT\", \"status\": \"DONE\", \"thinking\": \"\u518d\u60f3\u60f3\"}"}
	probe := antigravityProbe(lines, time.Minute)
	if probe.Signal == nil || probe.Signal.Kind != SignalActive || probe.Signal.Message != "思考规划中" {
		t.Fatalf("thinking signal: %+v", probe.Signal)
	}
}

func TestAntigravityAnsweredQuestionIsNoLongerAttention(t *testing.T) {
	lines := []string{"{\"step_index\": 7, \"type\": \"ASSISTANT\", \"tool_calls\": [{\"name\": \"ask_question\", \"args\": {\"questions\": \"[{\\\"question\\\": \\\"\u8981\u4e0d\u8981\u7ee7\u7eed\uff1f\\\"}]\"}}]}", "{\"step_index\": 8, \"type\": \"TOOL_OUTPUT\", \"tool_calls\": [{\"name\": \"run_terminal\"}]}"}
	probe := antigravityProbe(lines, time.Minute)
	if probe.Signal == nil || probe.Signal.Kind == SignalAttention {
		t.Fatalf("answered question still waiting: %+v", probe.Signal)
	}
}

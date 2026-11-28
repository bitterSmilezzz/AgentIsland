package sessionprobe

import "testing"

func TestCodexActiveCall(t *testing.T) {
	probe := ProbeCodex([]string{"{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call\",\"name\":\"shell\",\"arguments\":\"ls -la\",\"call_id\":\"call_1\"}}"}, "/tmp/rollout.jsonl")
	if probe.Signal == nil || probe.Signal.Kind != SignalActive {
		t.Fatalf("probe: %+v", probe)
	}
	if probe.Signal.Message == "" {
		t.Fatal("missing action")
	}
}

func TestCodexCallResolved(t *testing.T) {
	probe := ProbeCodex([]string{"{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call\",\"name\":\"shell\",\"arguments\":\"ls -la\",\"call_id\":\"call_1\"}}", "{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call_output\",\"call_id\":\"call_1\",\"output\":\"ok\"}}"}, "/tmp/rollout.jsonl")
	if probe.Signal != nil {
		t.Fatalf("resolved: %+v", probe.Signal)
	}
}

func TestCodexQuestion(t *testing.T) {
	probe := ProbeCodex([]string{"{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call\",\"name\":\"request_user_input\",\"arguments\":\"{\\\"message\\\": \\\"选哪个？\\\"}\",\"call_id\":\"call_2\"}}"}, "/tmp/rollout.jsonl")
	if probe.Signal == nil || probe.Signal.Kind != SignalAttention || probe.Signal.Message != "选哪个？" {
		t.Fatalf("probe: %+v", probe)
	}
}

func TestCodexTaskComplete(t *testing.T) {
	probe := ProbeCodex([]string{"{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\",\"turn_id\":\"turn_1\"}}"}, "/tmp/rollout.jsonl")
	if probe.Signal == nil || probe.Signal.Kind != SignalCompleted {
		t.Fatalf("probe: %+v", probe)
	}
}

func TestCodexReasoningClearsCompletion(t *testing.T) {
	probe := ProbeCodex([]string{"{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\",\"turn_id\":\"turn_1\"}}", "{\"type\":\"response_item\",\"payload\":{\"type\":\"reasoning\",\"summary\":[]}}"}, "/tmp/rollout.jsonl")
	if probe.Signal != nil {
		t.Fatalf("reasoning must clear completion: %+v", probe.Signal)
	}
}

func TestCodexUserTurnsClearsOpen(t *testing.T) {
	probe := ProbeCodex([]string{"{\"type\":\"response_item\",\"payload\":{\"type\":\"function_call\",\"name\":\"shell\",\"arguments\":\"ls -la\",\"call_id\":\"call_1\"}}", "{\"type\":\"event_msg\",\"payload\":{\"type\":\"message\",\"role\":\"user\",\"content\":[]}}"}, "/tmp/rollout.jsonl")
	if probe.Signal != nil {
		t.Fatalf("user turn must clear open: %+v", probe.Signal)
	}
}

func TestCodexUndecodable(t *testing.T) {
	probe := ProbeCodex([]string{"not json"}, "/tmp/rollout.jsonl")
	if !probe.Undecodable {
		t.Fatalf("probe: %+v", probe)
	}
}

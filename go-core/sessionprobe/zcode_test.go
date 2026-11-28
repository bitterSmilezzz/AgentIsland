package sessionprobe

import "testing"

func TestZCodeFreshToolCall(t *testing.T) {
	probe := ProbeZCode([]string{"{\"requestId\":\"req-1\",\"completedAt\":\"2026-11-24T01:39:00Z\",\"response\":{\"toolCalls\":[{\"name\":\"Read\",\"input\":{\"file_path\":\"a.go\"}}]}}"}, "/tmp/sess.jsonl", 1795484400000)
	if probe.Signal == nil || probe.Signal.Kind != SignalActive || probe.Signal.Message != "正在读取: a.go" {
		t.Fatalf("probe: %+v", probe)
	}
}

func TestZCodeStaleFallsBack(t *testing.T) {
	probe := ProbeZCode([]string{"{\"requestId\":\"req-2\",\"completedAt\":\"2026-11-24T01:00:00Z\",\"response\":{\"toolCalls\":[{\"name\":\"Read\",\"input\":{\"file_path\":\"a.go\"}}]}}"}, "/tmp/sess.jsonl", 1795484400000)
	if probe.Signal != nil {
		t.Fatalf("stale: %+v", probe.Signal)
	}
}

func TestZCodeReasoning(t *testing.T) {
	probe := ProbeZCode([]string{"{\"requestId\":\"req-3\",\"completedAt\":\"2026-11-24T01:39:00Z\",\"response\":{\"toolCalls\":[]}}"}, "/tmp/sess.jsonl", 1795484400000)
	if probe.Signal == nil || probe.Signal.Message != "正在推理" {
		t.Fatalf("probe: %+v", probe)
	}
}

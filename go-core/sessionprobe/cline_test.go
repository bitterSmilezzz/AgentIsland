package sessionprobe

import "testing"

func TestClineAttention(t *testing.T) {
	probe := ProbeCline([]string{"[{\"ask\":\"\",\"say\":\"\",\"text\":\"first\"},{\"ask\":\"followup\",\"text\":\"要继续吗？\"}]"}, "/tmp/ui.json")
	if probe.Signal == nil || probe.Signal.Kind != SignalAttention || probe.Signal.Message != "要继续吗？" {
		t.Fatalf("probe: %+v", probe)
	}
}

func TestClineActive(t *testing.T) {
	probe := ProbeCline([]string{"[{\"ask\":\"\",\"say\":\"\",\"text\":\"first\"},{\"say\":\"command\",\"text\":\"go test ./...\"}]"}, "/tmp/ui.json")
	if probe.Signal == nil || probe.Signal.Kind != SignalActive {
		t.Fatalf("probe: %+v", probe)
	}
}

func TestClineCompleted(t *testing.T) {
	probe := ProbeCline([]string{"[{\"ask\":\"\",\"say\":\"\",\"text\":\"first\"},{\"say\":\"completion_result\",\"text\":\"done\"}]"}, "/tmp/ui.json")
	if probe.Signal == nil || probe.Signal.Kind != SignalCompleted {
		t.Fatalf("probe: %+v", probe)
	}
}

func TestClineInvalid(t *testing.T) {
	probe := ProbeCline([]string{"not json"}, "/tmp/ui.json")
	if probe.Signal != nil {
		t.Fatalf("probe: %+v", probe)
	}
}

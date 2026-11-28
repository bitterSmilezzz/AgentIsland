package sessionprobe

import (
	"testing"
	"time"
)

func dshProbe(t *testing.T, rows string, age time.Duration) Probe {
	t.Helper()
	return ProbeDSH([]byte("{\"record\":{\"rows\":"+rows+"}}"), "/tmp/sess-42.json", age)
}

func TestDSHPendingApprovalBeatsOpenTurn(t *testing.T) {
	rows := "{\"approval\":{\"val\":{\"id\":\"ap-1\",\"toolName\":\"Bash\"}},\"sessionStats\":{\"val\":{\"openStep\":{\"step\":2,\"turn\":3}}}}"
	probe := dshProbe(t, rows, time.Minute)
	if probe.Signal == nil || probe.Signal.Kind != SignalAttention || probe.Signal.Message != "等待你批准执行: Bash" {
		t.Fatalf("approval signal: %+v", probe.Signal)
	}
}

func TestDSHOpenTurnFlattensTitleAndReportsStep(t *testing.T) {
	rows := "{\"title\":{\"val\":\"第一行\\n第二行\"},\"sessionStats\":{\"val\":{\"openStep\":{\"step\":2,\"turn\":3}}}}"
	probe := dshProbe(t, rows, time.Minute)
	if probe.Signal == nil || probe.Signal.Kind != SignalActive || probe.Signal.Message != "执行中: 第一行 第二行 (第 2 步)" || len(probe.Signal.Fingerprint) == 0 {
		t.Fatalf("active signal: %+v", probe.Signal)
	}
}

func TestDSHWindowsPreferActiveAndExpire(t *testing.T) {
	rows := "{\"sessionStats\":{\"val\":{\"openStep\":{\"step\":1}}}}"
	if probe := dshProbe(t, rows, 20*time.Minute); probe.Signal == nil || probe.Signal.Kind != SignalActive {
		t.Fatalf("20 minute projection should stay active: %+v", probe.Signal)
	}
	if probe := dshProbe(t, rows, 35*time.Minute); probe.Signal != nil {
		t.Fatalf("35 minute projection should fall back: %+v", probe.Signal)
	}
	finished := "{\"sessionStats\":{\"val\":{\"steps\":7,\"lastTurn\":3}}}"
	first, second := dshProbe(t, finished, time.Minute), dshProbe(t, finished, time.Minute)
	if first.Signal == nil || second.Signal == nil || first.Signal.Kind != SignalCompleted || *first.Signal != *second.Signal {
		t.Fatalf("completion identity: %+v %+v", first.Signal, second.Signal)
	}
	if probe := dshProbe(t, finished, 16*time.Minute); probe.Signal != nil {
		t.Fatalf("stale completion: %+v", probe.Signal)
	}
}

func TestDSHMalformedProjectionCarriesAReason(t *testing.T) {
	if probe := ProbeDSH([]byte("not json"), "/tmp/sess-9.json", time.Minute); !probe.Undecodable || probe.Health == nil {
		t.Fatalf("malformed projection: %+v", probe)
	}
	if probe := ProbeDSH([]byte("{\"record\":{\"nope\":1}}"), "/tmp/sess-9.json", time.Minute); probe.Signal != nil || probe.Undecodable {
		t.Fatalf("unknown shape: %+v", probe)
	}
}

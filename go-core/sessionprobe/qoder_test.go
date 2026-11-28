package sessionprobe

import "testing"

func TestQoderPrioritizesPendingApprovalAndClosesAnsweredTools(t *testing.T) {
	const path = "/fixtures/qoder/session.jsonl"
	rows := []string{
		`{"promptId":"first","humanInput":true,"message":{"role":"user"}}`,
		`{"message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"tool_use","id":"read","name":"Read","input":{"path":"project","file_path":"a.go"}},{"type":"tool_use","id":"approve","name":"exit_plan_mode"}]}}`,
	}
	assert := func(kind SignalKind, message, key string) {
		t.Helper()
		got := ProbeQoder(rows, path).Signal
		want := Signal{Kind: kind, Message: message, Fingerprint: fingerprint(path, key)}
		if got == nil || *got != want {
			t.Fatalf("signal = %+v, want %+v", got, want)
		}
	}
	assert(SignalAttention, "等你确认下一步方案", "qoder-approve")
	rows = append(rows, `{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"approve"}]}}`)
	assert(SignalActive, "读取: a.go", "qoder-read")
	rows = append(rows, `{"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"read"}]}}`)
	assert(SignalCompleted, "", "qoder-first")
	rows = append(rows, `{"promptId":"next","humanInput":"next request","message":{"role":"user"}}`)
	assert(SignalActive, "正在处理你的新指令", "qoder-turn-next")
}

func TestQoderCompletionIdentitySurvivesAssistantContinuation(t *testing.T) {
	const path = "/fixtures/qoder/session.jsonl"
	first := `{"promptId":"first","humanInput":true,"message":{"role":"user"}}`
	next := `{"promptId":"next","humanInput":true,"message":{"role":"user"}}`
	done := `{"promptId":"first","message":{"role":"assistant","id":"a","stop_reason":"end_turn"}}`
	continued := `{"promptId":"internal","message":{"role":"assistant","id":"b","stop_reason":"stop_sequence"}}`
	key := func(rows ...string) string {
		t.Helper()
		got := ProbeQoder(rows, path).Signal
		if got == nil || got.Kind != SignalCompleted {
			t.Fatalf("completion signal = %+v", got)
		}
		return got.Fingerprint
	}
	if key(first, done) != key(first, done, continued) || key(first, done, continued) == key(first, done, next, continued) {
		t.Fatal("completion identity did not follow the human turn")
	}
	if key(done) != key(continued) || key(done) != fingerprint(path, "qoder-session") {
		t.Fatal("completion without a human turn did not fall back to the session identity")
	}
}

func TestQoderOmitsPrivateToolHints(t *testing.T) {
	rows := []string{
		`{"message":{"role":"assistant","content":[{"type":"tool_use","id":"call","name":"Bash","input":{"command":"password: example-value","description":"other hint"}}]}}`,
	}
	if got := ProbeQoder(rows, "session.jsonl").Signal; got == nil || got.Kind != SignalActive || got.Message != "执行终端命令" {
		t.Fatalf("private input should use generic action wording: %+v", got)
	}
}

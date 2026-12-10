package sessioncatalog

import (
	"strings"
	"testing"
	"time"

	"agentisland.local/core/sessionprobe"
)

// Claude 一侧与 Codex 同形：ObserveClaudeArtifactWithCapture 由采样器调用，
// ReadClaudeArtifact 由任务面板调用，而 claudeArtifactBody 等函数的语句覆盖是 0.0%。
// 上一轮只补了 Codex 那一半，这是同一个缺口在另一个方言上的另一半。
//
// 判据分两类：三种 kind 各自该被认出来、以及一堆必须被拒的形状。
// 拒绝那半更重要——把一条不该展示的记录认成产出，用户会在任务面板里读到不属于他的内容。

const claudeSessionID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func claudeDoc(t *testing.T, fields string) []byte {
	t.Helper()
	return []byte(`{"type":"assistant","isSidechain":false,"sessionId":"` + claudeSessionID + `",` + fields + `}`)
}

func TestClaudeArtifactBodyReadsResultReview(t *testing.T) {
	const uuid = "11111111-2222-4333-8444-555555555555"
	line := claudeDoc(t, `"uuid":"`+uuid+`","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"第一段 "},{"type":"text","text":"第二段"}]}`)
	doc := decodeClaudeArtifactDoc(line)
	if doc == nil {
		t.Fatalf("the fixture must decode: %s", line)
	}
	ref, ok := sessionprobe.ClaudeResultEventRef(doc)
	if !ok {
		t.Fatal("the fixture must produce a result event reference")
	}
	text, _, _, found := claudeArtifactBody(line, claudeSessionID, ref, "result_review", nil, time.Now(), "")
	if !found {
		t.Fatal("a matching result_review must be recognised")
	}
	if text != "第一段 第二段" {
		t.Fatalf("every text block must be concatenated in order: %q", text)
	}

	// 用同一个 ref 但换一条记录：ref 不符时必须拒（这正是「提醒绑定具体事件」的落点）。
	other := claudeDoc(t, `"uuid":"22222222-3333-4444-8555-666666666666","message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"别的"}]}}`)
	if _, _, _, found := claudeArtifactBody(other, claudeSessionID, ref, "result_review", nil, time.Now(), ""); found {
		t.Fatal("a different event reference must be refused")
	}
}

func TestClaudeArtifactBodyReadsAPlan(t *testing.T) {
	line := claudeDoc(t, `"message":{"role":"assistant","content":[{"type":"tool_use","name":"ExitPlanMode","id":"tool_1","input":{"plan":"先做 A 再做 B"}}]}`)
	doc := decodeClaudeArtifactDoc(line)
	ref := hashArtifactJSON(map[string]any{"type": "tool_use", "name": "ExitPlanMode", "id": "tool_1", "input": map[string]any{"plan": "先做 A 再做 B"}})
	_ = doc
	text, _, _, found := claudeArtifactBody(line, claudeSessionID, ref, "plan_approval", nil, time.Now(), "")
	if !found || text != "先做 A 再做 B" {
		t.Fatalf("the inline plan must be returned as written: found=%v text=%q", found, text)
	}
}

func TestClaudeArtifactBodyReadsAQuestion(t *testing.T) {
	input := `{"questions":[{"question":"选哪个","options":[{"label":"A"}],"multiSelect":true}]}`
	line := claudeDoc(t, `"message":{"role":"assistant","content":[{"type":"tool_use","name":"AskUserQuestion","id":"tool_q","input":`+input+`}]}`)
	ref := hashArtifactJSON(map[string]any{"type": "tool_use", "name": "AskUserQuestion", "id": "tool_q",
		"input": map[string]any{"questions": []any{map[string]any{
			"question": "选哪个", "multiSelect": true,
			"options": []any{map[string]any{"label": "A"}},
		}}}})
	text, _, _, found := claudeArtifactBody(line, claudeSessionID, ref, "answer", nil, time.Now(), "")
	if !found {
		t.Fatal("a matching question must be recognised")
	}
	if !strings.Contains(text, "选哪个") {
		t.Fatalf("the question text must reach the body: %q", text)
	}
	// Claude 方言要把「可多选」写进正文：读者需要知道这一题能选几个。
	if !strings.Contains(text, "可多选") {
		t.Fatalf("a multi-select question must say so: %q", text)
	}
}

// 拒绝那半：每一条都对应一种「不该被当成产出」的形状。
func TestClaudeArtifactBodyRefusesWhatIsNotAnArtifact(t *testing.T) {
	cases := []struct {
		name string
		line []byte
	}{
		{"not JSON", []byte(`not json`)},
		{"invalid UTF-8", []byte{0xff, 0xfe}},
		{"a user turn, not an assistant one", []byte(`{"type":"user","isSidechain":false,"message":{"role":"user","content":[]}}`)},
		{"a sidechain record", []byte(`{"type":"assistant","isSidechain":true,"message":{"role":"assistant","content":[{"type":"text","text":"x"}]}}`)},
		{"another session", []byte(`{"type":"assistant","isSidechain":false,"sessionId":"ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff","message":{"role":"assistant","content":[{"type":"text","text":"x"}]}}`)},
		{"message role is not assistant", []byte(`{"type":"assistant","isSidechain":false,"message":{"role":"user","content":[{"type":"text","text":"x"}]}}`)},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			// 任何 ref 都不该让这些形状被认成产出。
			for _, kind := range []string{"result_review", "plan_approval", "answer"} {
				text, _, _, found := claudeArtifactBody(test.line, claudeSessionID, "whatever", kind, nil, time.Now(), "")
				if found || text != "" {
					t.Fatalf("%s must not be recognised as %s: %q", test.name, kind, text)
				}
			}
		})
	}
}

// 上一轮 Claude 侧与之对应的判断：一个 user turn 里若出现非 tool_result 的块，就是新的一轮，
// 而不是对上一条结果的回应。这条决定「晚到的 tool_result 会不会被当成新轮次」。
func TestClaudeStartsAnotherTurnDistinguishesAToolResultOnlyReply(t *testing.T) {
	for _, test := range []struct {
		name string
		line string
		want bool
	}{
		{"not a user record", `{"type":"assistant","message":{"content":[]}}`, false},
		{"only tool results", `{"type":"user","message":{"content":[{"type":"tool_result"}]}}`, false},
		{"a real user message", `{"type":"user","message":{"content":[{"type":"text","text":"再来"}]}}`, true},
		{"mixed blocks", `{"type":"user","message":{"content":[{"type":"tool_result"},{"type":"text","text":"x"}]}}`, true},
		{"no content at all", `{"type":"user","message":{}}`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			doc := decodeClaudeArtifactDoc([]byte(test.line))
			if got := claudeStartsAnotherTurn(doc); got != test.want {
				t.Fatalf("%s: want %v, got %v", test.name, test.want, got)
			}
		})
	}
}

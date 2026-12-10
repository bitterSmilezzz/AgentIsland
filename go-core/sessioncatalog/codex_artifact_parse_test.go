package sessioncatalog

import (
	"strings"
	"testing"
)

// 这两个解析函数在生产路径上可达——采样器用 ObserveCodexArtifact 把会话文件变成
// 任务来源、任务面板用 ReadCodexArtifact 读回产出正文——但它们的语句覆盖是 0.0%：
// 没有任何用例直接喂过一行会话记录。这比「某个分支没测到」更严重：整段解析从未执行。
//
// 判据分成两半：什么该被认出来、什么必须被拒绝。拒绝那半更重要——
// 把一条不该展示的记录认成产出，用户会在任务面板里读到不属于他的内容。

// 一行合法的「需要回答」记录：function_call / request_user_input。
func codexQuestionLine(t *testing.T, callID, arguments string) []byte {
	t.Helper()
	return []byte(`{"type":"response_item","payload":{"type":"function_call","name":"request_user_input","call_id":"` + callID + `","arguments":` + strconvQuote(arguments) + `}}`)
}

func strconvQuote(value string) string {
	// 只用于构造夹具：把参数字符串包成 JSON 字符串。
	return `"` + strings.ReplaceAll(strings.ReplaceAll(value, `\`, `\\`), `"`, `\"`) + `"`
}

func TestParseCodexArtifactReadsTheTwoRecognisedShapes(t *testing.T) {
	t.Run("a question with one option", func(t *testing.T) {
		line := codexQuestionLine(t, "call_1", `{"questions":[{"question":"选哪个","options":[{"label":"A"},{"label":"B"}]}]}`)
		record := parseCodexArtifact(line)
		if record.kind != "answer" || record.id != "call_1" {
			t.Fatalf("the question must be recognised: %+v", record)
		}
		if !strings.Contains(record.text, "选哪个") {
			t.Fatalf("the question text must reach the body: %q", record.text)
		}
		if record.ref == "" {
			t.Fatal("a recognised record must carry a reference")
		}
	})

	t.Run("a completed turn", func(t *testing.T) {
		line := []byte(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"turn_1","last_agent_message":"做完了"}}`)
		record := parseCodexArtifact(line)
		if record.kind != "result_review" || record.id != "turn_1" {
			t.Fatalf("the completion must be recognised: %+v", record)
		}
		if record.text != "做完了" {
			t.Fatalf("the last message is the body: %q", record.text)
		}
	})
}

// 拒绝那半：每一条都对应一种「不该被当成产出」的形状。
func TestParseCodexArtifactRefusesWhatIsNotAnArtifact(t *testing.T) {
	tooMany := `{"questions":[`
	for i := 0; i < 11; i++ {
		if i > 0 {
			tooMany += ","
		}
		tooMany += `{"question":"q`
		tooMany += itoaSmall(i)
		tooMany += `"}`
	}
	tooMany += `]}`

	cases := []struct {
		name string
		line []byte
	}{
		{"not JSON at all", []byte(`not json`)},
		{"trailing content", []byte(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t","last_agent_message":"x"}}{}`)},
		{"invalid UTF-8", []byte{0xff, 0xfe}},
		{"unknown event type", []byte(`{"type":"other","payload":{"type":"x"}}`)},
		{"a completion with an error", []byte(`{"type":"event_msg","payload":{"type":"task_complete","error":"boom","turn_id":"t","last_agent_message":"x"}}`)},
		{"empty call id", codexQuestionLine(t, "", `{"questions":[{"question":"q"}]}`)},
		{"an oversized call id", codexQuestionLine(t, strings.Repeat("a", 257), `{"questions":[{"question":"q"}]}`)},
		{"call id with a control character", codexQuestionLine(t, "a\u0000b", `{"questions":[{"question":"q"}]}`)},
		{"blank question text", codexQuestionLine(t, "call_1", `{"questions":[{"question":"   "}]}`)},
		{"no questions key", codexQuestionLine(t, "call_1", `{"other":1}`)},
		{"too many questions", codexQuestionLine(t, "call_1", tooMany)},
		{"arguments are not JSON", codexQuestionLine(t, "call_1", `not json`)},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			record := parseCodexArtifact(test.line)
			if record.kind != "" || record.id != "" || record.text != "" || record.ref != "" {
				t.Fatalf("%s must not be recognised as an artifact: %+v", test.name, record)
			}
		})
	}
}

func itoaSmall(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	return digits
}

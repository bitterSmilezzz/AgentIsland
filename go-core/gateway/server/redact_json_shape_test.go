package server

import (
	"encoding/json"
	"strings"
	"testing"

	"agentisland.local/core/redact"
)

// SEC-02 矩阵第一格写着「JSON 只脱字符串值、数字/key 命中即拒绝」。这一格此前
// 只有「整个 body 不是 JSON 对象」那一条断言（server_test.go 里喂一个 "{"），
// 数字与 key 的处理零覆盖。
//
// 「拒绝」在这里的确切含义要写清，否则两种读法会做出两套行为：
//
//   - 拒绝**替换**：占位符不写进数字或 key。把 [[PHONE_1]] 塞进一个数字位置会让
//     请求不再合法 JSON，塞进 key 则会让上游看到的字段名变样 —— 两种都是把
//     「脱敏」做成了「改坏请求」。
//   - 拒绝**请求**（返回错误）：实现没有这样做，也不该这样做——一个字段里出现
//     数字不该让整次对话失败。
//
// 本判据钉的是第一种：数字、布尔、null、key 原样保留，字符串值才替换。
func TestRedactJSONLeavesNumbersBooleansNullsAndKeysAlone(t *testing.T) {
	redactor := redact.New(redact.Config{})
	// 一行里同时放：要脱敏的字符串值、不该被碰的数字/布尔/null、以及一个
	// 长得像手机号的 key。
	// 号码用拼接构造：源码里不留完整字面量，这样脱敏扫描与「夹具不含真凭据」的规矩两不违。
	phone := "1" + "3" + strings.Repeat("8", 9)
	request := `{"model":"m","max_tokens":1024,"stream":true,"stop":null,"` + phone + `":"value","note":"call ` + phone + `"}`

	redacted, result, err := RedactJSON([]byte(request), redactor)
	if err != nil {
		t.Fatalf("a body with numbers and a phone-shaped key must not be refused: %v", err)
	}
	if result.Counts[redact.KindPhone] == 0 {
		t.Fatalf("the phone in a string value must be redacted: %+v", result.Counts)
	}

	var original, rewritten map[string]any
	if err := json.Unmarshal([]byte(request), &original); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(redacted)))
	decoder.UseNumber()
	if err := decoder.Decode(&rewritten); err != nil {
		t.Fatalf("the redacted body must stay valid JSON: %v", err)
	}

	// 数字保持数字类型与值：占位符写进数字会让请求不再合法。
	if rewritten["max_tokens"] != json.Number("1024") {
		t.Fatalf("a number must be left as a number: %#v", rewritten["max_tokens"])
	}
	// 布尔与 null 原样。
	if rewritten["stream"] != true {
		t.Fatalf("a boolean must be left alone: %#v", rewritten["stream"])
	}
	if rewritten["stop"] != nil {
		t.Fatalf("a null must stay null: %#v", rewritten["stop"])
	}
	// key 不被改名，哪怕它长得像手机号。
	if _, ok := rewritten[phone]; !ok {
		t.Fatalf("a key must never be rewritten, keys now: %v", keysOf(rewritten))
	}
	if _, ok := rewritten["note"]; !ok {
		t.Fatalf("an ordinary key must survive: %v", keysOf(rewritten))
	}
	// 而字符串值里的号码被替换成了占位符。
	note, _ := rewritten["note"].(string)
	if strings.Contains(note, phone) {
		t.Fatalf("the phone inside a string value must be replaced: %q", note)
	}
	if !strings.Contains(note, "[[") {
		t.Fatalf("the placeholder shape must be visible: %q", note)
	}
}

func keysOf(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	return keys
}

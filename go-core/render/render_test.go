package render

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func cases() []Preview {
	ntfy := ChannelConfig{TopicOrURL: "my-agent-island-topic"}
	serverchan := ChannelConfig{
		TopicOrURL:          "SENDKEY",
		URLTemplate:         "https://sctapi.ftqq.com/{key}.send?title={title}&desp={body}",
		UseJSONBody:         false,
		IncludeActionDetail: true,
	}
	smtp := ChannelConfig{
		SMTPHost: "smtp.example.com",
		SMTPPort: 465,
		SMTPUser: "smtp-sender",
		SMTPTo:   "smtp-receiver",
	}
	detail := "git commit -m a && curl x#y"
	message := "等待你的确认"
	attention := NewInputs("Qoder", EventAttention, 0)
	attention.ActionDetail = &detail
	attention.Message = &message
	return []Preview{
		BuildPreview(NewInputs("Qoder", EventAttention, 0), ChannelNtfy, ntfy, nil),
		BuildPreview(NewInputs("Claude", EventCompleted, 95), ChannelNtfy, ntfy, nil),
		BuildPreview(attention, ChannelCustomHTTP, serverchan, nil),
		BuildPreview(NewInputs("Claude", EventFailure, 0), ChannelSmtpEmail, smtp, nil),
		BuildPreview(NewInputs("Qoder", EventSchedule, 0), ChannelFeishuBot, ChannelConfig{}, nil),
	}
}

func TestPreviewsMatchTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/previews.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	var expected []Preview
	if err := json.Unmarshal(want, &expected); err != nil {
		t.Fatalf("golden does not decode: %v", err)
	}
	got := cases()
	if len(got) != len(expected) {
		t.Fatalf("case count: got %d want %d", len(got), len(expected))
	}
	encoded, err := MarshalDocument(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(encoded)) != strings.TrimSpace(string(want)) {
		t.Fatalf("previews differ\n--- got ---\n%s\n--- want ---\n%s", encoded, want)
	}
}

func TestTextEscapingKeepsEachFormatSeparate(t *testing.T) {
	if got := HeaderValue("Qoder · 等待你确认"); got != "Qoder%20%C2%B7%20%E7%AD%89%E5%BE%85%E4%BD%A0%E7%A1%AE%E8%AE%A4" {
		t.Fatalf("header: %s", got)
	}
	if got := HeaderValue("a b"); got != "a%20b" {
		t.Fatalf("header space: %s", got)
	}
	command := "git commit -m a && curl x#y"
	query := QueryValue(command)
	for _, banned := range []string{"&", "#", "="} {
		if strings.Contains(query, banned) {
			t.Fatalf("query must not contain %q: %s", banned, query)
		}
	}
	if query != "git%20commit%20-m%20a%20%26%26%20curl%20x%23y" {
		t.Fatalf("query: %s", query)
	}
	if got := FormValue("a b"); got != "a+b" {
		t.Fatalf("form: %s", got)
	}
	if got := JSONString("line\"one\n"); got != "\"line\\\"one\\n\"" {
		t.Fatalf("json: %s", got)
	}
	if got := DroppingJSONQuotes(JSONString("x")); got != "x" {
		t.Fatalf("drop quotes: %s", got)
	}
}

func TestMaskingNeverLeaksCredentials(t *testing.T) {
	if got := Masked("abcdefgh"); got != "ab••••gh" {
		t.Fatalf("mask: %s", got)
	}
	if got := Masked("ab"); got != "••" {
		t.Fatalf("short mask: %s", got)
	}
	url := "https://sctapi.ftqq.com/SCT1234567890abcdef.send?title=x&sendkey=abc123def456ghi7"
	masked := MaskedURL(url)
	if strings.Contains(masked, "SCT1234567890abcdef") || strings.Contains(masked, "abc123def456ghi7") {
		t.Fatalf("leaked: %s", masked)
	}
	hook := "https://open.feishu.cn/open-apis/bot/v2/hook/abcdef123456"
	if got := MaskedURL(hook); strings.Contains(got, "abcdef123456") {
		t.Fatalf("hook leaked: %s", got)
	}
	if !SensitiveHeader("Authorization") || !SensitiveHeader("X-Api-Key") || SensitiveHeader("X-Title") {
		t.Fatal("sensitive header classification")
	}
}

func TestDurationShortMatchesIslandCopy(t *testing.T) {
	cases := map[float64]string{0: "0秒", 59: "59秒", 60: "1分", 95: "1分", 3600: "1小时", 7200: "2小时", 172800: "2天"}
	for input, want := range cases {
		if got := DurationShort(input); got != want {
			t.Fatalf("%v -> %s, want %s", input, got, want)
		}
	}
}

func TestActionDetailStaysOutOfTheBodyUnlessAsked(t *testing.T) {
	quiet := Render(NewInputs("Qoder", EventAttention, 0), ChannelConfig{})
	if strings.Contains(quiet.Body, "动作") {
		t.Fatalf("action leaked: %s", quiet.Body)
	}
	detail := "git push"
	inputs := NewInputs("Qoder", EventAttention, 0)
	inputs.ActionDetail = &detail
	verbose := Render(inputs, ChannelConfig{IncludeActionDetail: true})
	if !strings.Contains(verbose.Body, "动作：git push") {
		t.Fatalf("action missing: %s", verbose.Body)
	}
}

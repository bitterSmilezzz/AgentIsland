package remote

import (
	"testing"

	"agentisland.local/core/settings"
)

func TestChannelMetadataAndSecrets(t *testing.T) {
	if channel, ok := Parse("customHTTP"); !ok || channel != CustomHTTP {
		t.Fatal(channel, ok)
	}
	channel, raw := ResolveKind("futureChannel")
	if channel != Ntfy || raw != "futureChannel" {
		t.Fatalf("fallback: %v %q", channel, raw)
	}
	if Ntfy.SecretName() != "remote.ntfy" || CustomHTTP.SecretName() != "remote.customHTTP" || SmtpEmail.SecretName() != "remote.smtpEmail" {
		t.Fatal("credential entry names drifted from the shipped service")
	}
	if Service != "com.agentisland.remote" {
		t.Fatal(Service)
	}
}

func TestNtfyReadinessAndWarnings(t *testing.T) {
	cases := map[string]string{
		"":                       "缺主题名或服务器地址",
		"ntfy.mine.local/island": "像是要自建服务器的地址，但少了 http:// 或 https:// 前缀",
		"主题":                     "主题名只能是无空格的 ASCII 字符",
		"a b":                    "主题名只能是无空格的 ASCII 字符",
	}
	for value, want := range cases {
		if got := Ntfy.MissingField(settings.ChannelConfig{TopicOrURL: value}, false); got != want {
			t.Fatalf("%q => %q, want %q", value, got, want)
		}
	}
	if got := Ntfy.MissingField(settings.ChannelConfig{TopicOrURL: "island"}, false); got != "" {
		t.Fatalf("valid topic refused: %q", got)
	}
	if got := Ntfy.InsecureEndpoint(settings.ChannelConfig{TopicOrURL: "http://ntfy.example/island"}); got == "" {
		t.Fatal("plain http endpoint accepted silently")
	}
}

func TestCustomHTTPAndSMTPReadiness(t *testing.T) {
	config := settings.ChannelConfig{URLTemplate: "https://example.test/send", BodyTemplate: ""}
	if got := CustomHTTP.MissingField(config, false); got != "缺请求体模板：各家字段名不同，请填写类似 \"title={title}&desp={body}\" 的形状" {
		t.Fatalf("body: %q", got)
	}
	config.BodyTemplate = "title={title}&desp={body}"
	if got := CustomHTTP.MissingField(config, false); got != "" {
		t.Fatalf("valid body refused: %q", got)
	}
	config.URLTemplate = "https://example.test/{key}"
	if got := CustomHTTP.MissingField(config, false); got == "" {
		t.Fatal("missing key not reported")
	}
	smtp := settings.ChannelConfig{SMTPHost: "smtp.test", SMTPUser: "a", SMTPTo: "b", SMTPPort: 587}
	if got := SmtpEmail.MissingField(smtp, true); got == "" {
		t.Fatal("STARTTLS accepted")
	}
	smtp.SMTPPort = 465
	if got := SmtpEmail.MissingField(smtp, false); got == "" {
		t.Fatal("missing SMTP credential not reported")
	}
	plain := settings.ChannelConfig{URLTemplate: "https://api.test/send/ABCDEFGHIJKLMNOP1234"}
	if got := CustomHTTP.PlaintextSecret(plain); got == "" {
		t.Fatal("embedded token not reported")
	}
}

func TestQuietHoursAndPresencePolicy(t *testing.T) {
	policy := settings.Policy{QuietStart: "22:00", QuietEnd: "07:00", AwayIdleSeconds: 120}
	if !InQuietHours(policy, 23*60) || !InQuietHours(policy, 6*60) || InQuietHours(policy, 12*60) {
		t.Fatal("cross-midnight quiet hours are wrong")
	}
	bogus := settings.Policy{QuietStart: "25:00", QuietEnd: "07:00"}
	if InQuietHours(bogus, 0) {
		t.Fatal("invalid quiet hour did not degrade to off")
	}
	if !IsAway(policy, Presence{}) || !IsAway(policy, Presence{IdleSeconds: nil}) {
		t.Fatal("unknown presence must fail open")
	}
	idle := 30.0
	if IsAway(policy, Presence{IdleSeconds: &idle}) {
		t.Fatal("present user judged away")
	}
	if IsAway(policy, Presence{ScreenLocked: true, IdleSeconds: &idle}) == false {
		t.Fatal("locked screen judged present")
	}
}

func TestBuildStatusRedactsUnknownChannel(t *testing.T) {
	policy := settings.Policy{SendCompleted: true, SendAttention: true, ThrottleSeconds: 1, AwayIdleSeconds: 1}
	status := BuildStatus("future", nil, policy, false, 12*60, Presence{})
	if status.Kind != "ntfy" || status.UnrecognizedKind == nil || *status.UnrecognizedKind != "future" {
		t.Fatalf("fallback status: %+v", status)
	}
	if status.Policy.ThrottleSeconds != 15 || status.Policy.AwayIdleSeconds != 30 {
		t.Fatal("policy normalization failed")
	}
	if !status.AwayNow || status.AwayReason != "取不到输入时长" {
		t.Fatal("unknown presence should be fail-open")
	}
	if len(status.Allows) != 8 {
		t.Fatal("event allow list missing")
	}
	if status.Readiness == nil {
		t.Fatal("unconfigured ntfy should not look ready")
	}
}

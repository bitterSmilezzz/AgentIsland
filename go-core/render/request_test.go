package render

import (
	"strings"
	"testing"
)

// The Feishu webhook is the only address a bot credential may be sent to. Every
// rejection below is a way to make the client talk to somewhere else, so each
// one is asserted with the exact reason it must be refused for. Removing the
// scheme, host, port or hook-id check kept the package green before.
func TestFeishuWebhookAcceptsOnlyTheRealHook(t *testing.T) {
	hook := "https://open.feishu.cn/open-apis/bot/v2/hook/0123456789abcdef"
	webhook, signing, ok := FeishuCredentials(hook)
	if !ok {
		t.Fatalf("the documented hook must be accepted")
	}
	if webhook != hook || signing != "" {
		t.Fatalf("bare hook: %q %q", webhook, signing)
	}

	document := `{"webhook":"` + hook + `","signingSecret":"s3cr3t"}`
	webhook, signing, ok = FeishuCredentials(document)
	if !ok || webhook != hook || signing != "s3cr3t" {
		t.Fatalf("JSON document form: %q %q %v", webhook, signing, ok)
	}

	cases := []string{
		"http://open.feishu.cn/open-apis/bot/v2/hook/0123456789abcdef",       // not https
		"https://open.feishu.cn.evil.test/open-apis/bot/v2/hook/0123456789",  // host suffix trick
		"https://evil.test/open-apis/bot/v2/hook/0123456789abcdef",           // wrong host
		"https://open.feishu.cn:8443/open-apis/bot/v2/hook/0123456789abcdef", // wrong port
		"https://open.feishu.cn/open-apis/bot/v2/hook/",                      // no hook id
		"https://open.feishu.cn/open-apis/bot/v2/hook/0123/4567",             // hook id with a separator
		"https://user:pass@open.feishu.cn/open-apis/bot/v2/hook/0123456789",  // embedded credentials
		"https://open.feishu.cn/open-apis/bot/v2/hook/0123456789?a=b",        // query
		"https://open.feishu.cn/open-apis/bot/v2/hook/0123456789#frag",       // fragment
		"https://open.feishu.cn/im/v1/messages",                              // other API path
	}
	for _, candidate := range cases {
		if _, _, ok := FeishuCredentials(candidate); ok {
			t.Errorf("must be refused: %s", candidate)
		}
	}
}

// OneBot is a local bridge. A control character, an embedded credential, a
// query or a fragment must all be refused before the address is used.
func TestOneBotURLAcceptsOnlyAPlainAddress(t *testing.T) {
	base, ok := OneBotURL("http://127.0.0.1:5700/")
	if !ok || base != "http://127.0.0.1:5700" {
		t.Fatalf("trailing slash must be stripped: %q %v", base, ok)
	}
	if base, ok := OneBotURL(" https://bot.internal:8080 "); !ok || base != "https://bot.internal:8080" {
		t.Fatalf("surrounding space must be trimmed: %q %v", base, ok)
	}
	for _, candidate := range []string{
		"http://127.0.0.1:5700/a\x00b",
		"http://127.0.0.1:5700/a\tb", // url.Parse tolerates a tab; this layer must not
		"http://127.0.0.1:5700/a\x7fb",
		"ftp://127.0.0.1:5700",
		"127.0.0.1:5700",
		"http://user:pass@127.0.0.1:5700",
		"http://127.0.0.1:5700?token=x",
		"http://127.0.0.1:5700#frag",
		"",
	} {
		if _, ok := OneBotURL(candidate); ok {
			t.Errorf("must be refused: %q", candidate)
		}
	}
}

// A preview exists so the user can see which bytes would leave the machine
// before any of them do. The SMTP password is such a byte: it must be masked in
// the preview and present only in the real request.
func TestSMTMPasswordIsMaskedOnlyInThePreview(t *testing.T) {
	secret := "hunter2-plain"
	config := ChannelConfig{SMTPHost: "smtp.invalid", SMTPPort: 587, SMTPUser: "user@example.test", SMTPTo: "to@example.test"}
	message := Message{Title: "T", Body: "B"}

	preview := RenderRequest(message, ChannelSmtpEmail, config, &secret, true)
	if preview.SMTP == nil {
		t.Fatal("the preview must carry the target")
	}
	if preview.SMTP.Password != maskedBullet {
		t.Fatalf("the preview must mask the password, got %q", preview.SMTP.Password)
	}

	real := RenderRequest(message, ChannelSmtpEmail, config, &secret, false)
	if real.SMTP == nil || real.SMTP.Password != secret {
		t.Fatalf("the real request must carry the password")
	}

	without := RenderRequest(message, ChannelSmtpEmail, config, nil, true)
	if without.SMTP != nil {
		t.Fatalf("no credential means no target, got %+v", without.SMTP)
	}
	if without.Method != "SMTP" || len(without.Headers) != 1 || without.Headers[0].Value != "T" {
		t.Fatalf("the readable subject must survive: %+v", without)
	}
}

// The custom HTTP key is the same rule on another channel: masked in the
// preview, and the raw value must not appear anywhere in it.
func TestCustomHTTPKeyNeverAppearsInThePreview(t *testing.T) {
	secret := "sk-live-abcdefghijklmnop"
	config := ChannelConfig{URLTemplate: "https://api.invalid/send", BodyTemplate: "key={key}&title={title}"}
	message := Message{Title: "T", Body: "B"}
	preview := RenderRequest(message, ChannelCustomHTTP, config, &secret, true)
	if strings.Contains(preview.Body, secret) || strings.Contains(preview.URL, secret) {
		t.Fatalf("the preview leaks the key: %q %q", preview.URL, preview.Body)
	}
	real := RenderRequest(message, ChannelCustomHTTP, config, &secret, false)
	if !strings.Contains(real.Body, secret) {
		t.Fatalf("the real request must carry the key: %q", real.Body)
	}
}

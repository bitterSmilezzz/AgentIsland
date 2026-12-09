package render

import (
	"strings"
	"testing"
)

// MaskedPreview is the text a user reads to decide whether to let a
// notification leave the machine. Its parts are covered separately (Masked,
// MaskedURL, SensitiveHeader), but the assembled result was not: nothing pinned
// that a sensitive header is actually masked in the preview, that an
// insensitive one is not, that the SMTP password never appears, and that the
// request line shows the method and the masked URL. Each of those is a move
// that would look like a small formatting change and would leak or hide.

func checkChannel(name Channel) *Channel { return &name }

func previewRequest(t *testing.T, request Request) string {
	t.Helper()
	return request.MaskedPreview()
}

func TestPreviewMasksSensitiveHeadersAndKeepsTheRest(t *testing.T) {
	secret := "Bearer abcdefghijklmnop"
	request := Request{
		Method: "POST",
		URL:    "https://example.invalid/notify",
		Headers: []HttpField{
			{Name: "Authorization", Value: secret},
			{Name: "X-Api-Key", Value: "k-1234567890abcdef"},
			{Name: "Content-Type", Value: "application/json"},
		},
	}
	got := previewRequest(t, request)
	for _, leaked := range []string{secret, "k-1234567890abcdef"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("a credential appeared in the preview: %q", got)
		}
	}
	// The header names must still be visible: the preview's job is to show which
	// headers go out, so hiding the name would hide half the answer.
	for _, name := range []string{"Authorization", "X-Api-Key", "Content-Type"} {
		if !strings.Contains(got, name) {
			t.Fatalf("header %q is missing from the preview: %q", name, got)
		}
	}
	// And an insensitive header keeps its value byte-for-byte: masking
	// everything would be safe and useless.
	if !strings.Contains(got, "Content-Type: application/json") {
		t.Fatalf("an insensitive header was rewritten: %q", got)
	}
}

func TestPreviewMasksTheURLAndShowsTheMethod(t *testing.T) {
	request := Request{
		Method: "GET",
		URL:    "https://sctapi.ftqq.com/SCT1234567890abcdef.send?title=x&sendkey=abc123def456ghi7",
	}
	got := previewRequest(t, request)
	if !strings.HasPrefix(got, "GET ") {
		t.Fatalf("the request line must start with the method: %q", got)
	}
	for _, leaked := range []string{"SCT1234567890abcdef", "abc123def456ghi7"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("the URL leaked %q: %q", leaked, got)
		}
	}
}

func TestPreviewNeverPrintsTheSMTPSettingsThatCanAuthenticate(t *testing.T) {
	// The SMTP block names host, port and both addresses — that is the routing
	// information a user needs. The password is replaced by a fixed marker
	// rather than masked in place: a masked password would still reveal its
	// length, and the value never has to be shown at all.
	smtp := &SmtpTarget{Host: "smtp.example.invalid", Port: 587, User: "a@example.invalid", From: "a@example.invalid", To: "b@example.invalid"}
	request := Request{Method: "SMTP", SMTP: smtp}
	got := previewRequest(t, request)
	for _, want := range []string{"smtp.example.invalid", "587", "a@example.invalid", "b@example.invalid", "密码=••••••"} {
		if !strings.Contains(got, want) {
			t.Fatalf("the SMTP block is missing %q: %q", want, got)
		}
	}
}

func TestPreviewBlanksDeclaredSecretsInTheBody(t *testing.T) {
	// A custom-HTTP body carries the credential inside JSON rather than in a
	// header, so the preview has to rewrite the declared fields. Only the two
	// declared names are blanked: rewriting every string would turn the preview
	// into something the user cannot recognise as their own payload.
	request := Request{
		Method:        "POST",
		URL:           "https://example.invalid/hook",
		ResponseCheck: checkChannel("custom_http"),
		Body:          `{"text":"hello","token":"secret-token-value","sign":"secret-sign-value","other":"keep me"}`,
	}
	got := previewRequest(t, request)
	for _, leaked := range []string{"secret-token-value", "secret-sign-value"} {
		if strings.Contains(got, leaked) {
			t.Fatalf("a declared secret survived the preview: %q", got)
		}
	}
	if !strings.Contains(got, "hello") || !strings.Contains(got, "keep me") {
		t.Fatalf("the preview blanked more than the declared fields: %q", got)
	}
}

func TestPreviewKeepsABodyThatIsNotJSON(t *testing.T) {
	// Only a JSON body with a response check has declared fields to blank. A
	// form-encoded or plain body must come through untouched, because a failed
	// parse is not a reason to drop the body — the user is looking at it
	// precisely to see what would be sent.
	request := Request{
		Method:        "POST",
		URL:           "https://example.invalid/hook",
		ResponseCheck: checkChannel("custom_http"),
		Body:          "text=hello&channel=alert",
	}
	got := previewRequest(t, request)
	if !strings.Contains(got, "text=hello&channel=alert") {
		t.Fatalf("a non-JSON body was rewritten: %q", got)
	}
}

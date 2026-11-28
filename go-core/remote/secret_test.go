package remote

import (
	"errors"
	"testing"
)

type fakeSecrets struct {
	values map[string]string
	fail   bool
}

func (f *fakeSecrets) exists(name string) bool { _, ok := f.values[name]; return ok }
func (f *fakeSecrets) read(name string) (string, bool) {
	value, ok := f.values[name]
	return value, ok
}
func (f *fakeSecrets) write(name, value string) error {
	if f.fail {
		return errors.New("denied")
	}
	f.values[name] = value
	return nil
}
func (f *fakeSecrets) remove(name string) bool {
	if _, ok := f.values[name]; !ok {
		return false
	}
	delete(f.values, name)
	return true
}

func withSecrets(t *testing.T, backend secretBackend) {
	t.Helper()
	previous := secrets
	secrets = backend
	t.Cleanup(func() { secrets = previous })
}

func TestSetSecretValidationAndDeletion(t *testing.T) {
	backend := &fakeSecrets{values: map[string]string{}}
	withSecrets(t, backend)
	if result := SetSecret(FeishuBot, "https://open.feishu.cn/open-apis/bot/v2/hook/abc123"); result.Kind != "ok" {
		t.Fatalf("valid feishu: %+v", result)
	}
	if backend.values[FeishuBot.SecretName()] == "" {
		t.Fatal("secret was not stored under the fixed channel entry")
	}
	for _, value := range []string{
		"http://open.feishu.cn/open-apis/bot/v2/hook/abc",
		"https://evil.example/open-apis/bot/v2/hook/abc",
		"https://open.feishu.cn/open-apis/bot/v2/hook/abc?x=1",
		"https://open.feishu.cn/open-apis/bot/v2/hook/",
		"https://open.feishu.cn/open-apis/bot/v2/hook/abc_def",
	} {
		if result := SetSecret(FeishuBot, value); result.Kind != "refused" {
			t.Fatalf("invalid webhook accepted: %q %+v", value, result)
		}
	}
	if result := SetSecret(QqOneBot, "token with space"); result.Kind != "refused" {
		t.Fatalf("whitespace token accepted: %+v", result)
	}
	if result := SetSecret(FeishuBot, "https://open.feishu.cn/open-apis/bot/v2/hook/abc123"); result.Kind != "ok" {
		t.Fatalf("rewrite: %+v", result)
	}
	backend.values[CustomHTTP.SecretName()] = "x"
	if result := SetSecret(CustomHTTP, "  "); result.Kind != "ok" || backend.exists(CustomHTTP.SecretName()) {
		t.Fatalf("empty value did not delete: %+v", result)
	}
	if result := SetSecret(CustomHTTP, ""); result.Kind != "refused" {
		t.Fatalf("deleting an absent entry should refuse: %+v", result)
	}
}

func TestSecretWriteFailureIsSurfaced(t *testing.T) {
	backend := &fakeSecrets{values: map[string]string{}, fail: true}
	withSecrets(t, backend)
	result := SetSecret(QqPushPlus, "token-value")
	if result.Kind != "refused" || result.Reason == "" {
		t.Fatalf("keychain refusal was swallowed: %+v", result)
	}
}

func TestSecretReadOnlyForSendPath(t *testing.T) {
	backend := &fakeSecrets{values: map[string]string{"remote.smtpEmail": "smtp-secret"}}
	withSecrets(t, backend)
	if value, ok := SecretReadFor(SmtpEmail); !ok || value != "smtp-secret" {
		t.Fatalf("read: %q %v", value, ok)
	}
	if _, ok := SecretReadFor(Ntfy); ok {
		t.Fatal("ntfy must not have a keychain entry")
	}
	if !SecretExists(SmtpEmail.SecretName()) || SecretExists("") {
		t.Fatal("existence reporting is wrong")
	}
}

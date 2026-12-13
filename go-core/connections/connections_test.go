package connections

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) (Store, Draft) {
	t.Helper()
	store := NewStore(filepath.Join(t.TempDir(), "connections.v1.json"))
	return store, Draft{
		Kind:          KindCustomEndpoint,
		Name:          "本地服务",
		BaseURL:       "http://localhost:8080/proxy",
		CredentialRef: &CredentialRef{Kind: "environment", Name: "FIXTURE_AUTH"},
		Auth:          NoneAuth(),
		Enabled:       true,
	}
}

// snap builds a snapshot around one entry without going through Save, so
// validation cases are not blocked by the save path refusing first.
func snap(item Connection) Snapshot {
	if item.ID == "" {
		item.ID = "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	}
	if item.Name == "" {
		item.Name = "x"
	}
	if item.BaseURL == "" {
		item.BaseURL = "https://a.test/"
	}
	if item.Kind == "" {
		item.Kind = KindNewApi
	}
	if item.Auth.Kind == "" {
		item.Auth = NoneAuth()
	}
	if item.UpdatedMS < item.CreatedMS {
		item.UpdatedMS = item.CreatedMS
	}
	return Snapshot{SchemaVersion: 1, Items: []Connection{item}}
}

func TestGoldenSnapshotRoundTripsByteForByte(t *testing.T) {
	want, err := os.ReadFile("testdata/snapshot.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	var data Snapshot
	if err := strict(want, &data); err != nil {
		t.Fatalf("golden does not decode: %v", err)
	}
	if err := validate(data); err != nil {
		t.Fatalf("golden fails validation: %v", err)
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(encoded)) != strings.TrimSpace(string(want)) {
		t.Fatalf("re-encoded snapshot differs: got %s want %s", encoded, want)
	}
}

func TestSaveEditRemoveKeepsIdentityAndTimestamps(t *testing.T) {
	store, draft := fixture(t)
	created, err := store.Save(draft, 0, 1_700_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	if created.Revision != 1 || len(created.Items) != 1 {
		t.Fatalf("create: %+v", created)
	}
	item := created.Items[0]
	if !validUUID(item.ID) || item.CreatedMS != 1_700_000_000_000 {
		t.Fatalf("identity: %+v", item)
	}
	if item.BaseURL != "http://localhost:8080/proxy/" {
		t.Fatalf("url not normalized: %q", item.BaseURL)
	}
	before, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(draft, 0, 1_700_000_000_100); err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatalf("stale revision: %v", err)
	}
	after, err := os.ReadFile(store.path)
	if err != nil || string(after) != string(before) {
		t.Fatal("a refused save rewrote the file")
	}
	id := item.ID
	draft.ID = &id
	draft.Name = "改名"
	edited, err := store.Save(draft, 1, 1_600_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	got := edited.Items[0]
	if got.ID != item.ID || got.CreatedMS != item.CreatedMS || got.UpdatedMS != item.UpdatedMS {
		t.Fatalf("edit drifted: %+v", got)
	}
	if got.Name != "改名" {
		t.Fatalf("name: %q", got.Name)
	}
	removed, err := store.Remove(item.ID, 2)
	if err != nil || len(removed.Items) != 0 || removed.Revision != 3 {
		t.Fatalf("remove: %+v %v", removed, err)
	}
	if _, err := store.Remove(item.ID, 3); err == nil {
		t.Fatal("removing a missing connection succeeded")
	}
}

func TestValidationRefusalsMatchTheRustMessages(t *testing.T) {
	env := &CredentialRef{Kind: "environment", Name: "FIX"}
	cases := []struct {
		name string
		data Snapshot
		want string
	}{
		{"schema", Snapshot{SchemaVersion: 2}, "连接配置版本不受支持"},
		{"revision", Snapshot{SchemaVersion: 1, Revision: maxSafeInt + 1}, "连接配置版本超出范围"},
		{"duplicate id", Snapshot{SchemaVersion: 1, Items: []Connection{
			{ID: "6ba7b810-9dad-11d1-80b4-00c04fd430c8", Kind: KindNewApi, Name: "a", BaseURL: "https://a.test/", Auth: NoneAuth(), CreatedMS: 1, UpdatedMS: 1},
			{ID: "6ba7b810-9dad-11d1-80b4-00c04fd430c8", Kind: KindNewApi, Name: "b", BaseURL: "https://a.test/", Auth: NoneAuth(), CreatedMS: 1, UpdatedMS: 1},
		}}, "连接身份无效"},
		{"credential in name", snap(Connection{Name: "sk-" + strings.Repeat("a", 24)}), "连接名称应为"},
		{"padded name", snap(Connection{Name: " 名字 "}), "连接名称应为"},
		{"bad env name", snap(Connection{CredentialRef: &CredentialRef{Kind: "environment", Name: "lower_case"}}), "凭据引用须为大写环境变量名"},
		{"header injection", snap(Connection{Auth: HeaderAuth("bad header"), CredentialRef: env}), "自定义认证头名"},
		{"auth without source", snap(Connection{Auth: BearerAuth()}), "该认证方案需要先指定凭据来源"},
		{"refresh without auth", snap(Connection{CredentialRef: env, Refresh: &Refresh{TokenURL: "https://a.test/token/", ClientID: "c", RefreshTokenEnv: "FIX"}}), "声明了令牌刷新却没有认证方案"},
		{"plaintext token endpoint", snap(Connection{Auth: BearerAuth(), CredentialRef: env, Refresh: &Refresh{TokenURL: "http://a.test/token/", ClientID: "c", RefreshTokenEnv: "FIX"}}), "令牌端点必须使用 HTTPS"},
		{"quota traversal", snap(Connection{Quota: &QuotaConfig{Endpoint: "../etc", BalancePath: "data.quota"}}), "余额相对路径格式无效"},
		{"quota path", snap(Connection{Quota: &QuotaConfig{Endpoint: "api/user", BalancePath: "data..quota"}}), "余额提取路径须为点分隔的属性名"},
		{"stale url form", snap(Connection{BaseURL: "https://a.test"}), "连接地址格式无效"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validate(tc.data)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestNormalizeURLRules(t *testing.T) {
	valid := map[string]string{
		"http://localhost:8080/proxy": "http://localhost:8080/proxy/",
		"HTTPS://API.Example.com/v1":  "https://api.example.com/v1/",
		"http://a.test":               "http://a.test/",
		"https://a.test:443/x":        "https://a.test/x/",
	}
	for input, want := range valid {
		got, err := normalizeURL(input)
		if err != nil || got != want {
			t.Fatalf("%q -> %q (%v), want %q", input, got, err, want)
		}
	}
	rejected := map[string]string{
		"http://a.test/?q=1":   "登录信息",
		"http://a.test/#frag":  "登录信息",
		"http://u:p@a.test/":   "登录信息",
		"ftp://a.test/":        "HTTP 或 HTTPS",
		"not a url":            "HTTP 或 HTTPS",
		"http://a.test/sk-abc": "凭据",
	}
	for input, want := range rejected {
		if _, err := normalizeURL(input); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%q accepted: %v", input, err)
		}
	}
}

func TestCredentialSendingEndpointsMustBeLoopbackOrHTTPS(t *testing.T) {
	store, draft := fixture(t)
	draft.Auth = BearerAuth()
	draft.CredentialRef = &CredentialRef{Kind: "environment", Name: "FIXTURE_AUTH"}
	draft.BaseURL = "http://remote.test/"
	if _, err := store.Save(draft, 0, 1); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("plaintext credential endpoint accepted: %v", err)
	}
	draft.BaseURL = "http://localhost:8080/"
	if _, err := store.Save(draft, 0, 1); err != nil {
		t.Fatalf("loopback gateway refused: %v", err)
	}
	list, err := store.List()
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("stored entry unreadable: %+v %v", list, err)
	}
}

func TestCorruptFileIsReportedAndLeftAlone(t *testing.T) {
	store, _ := fixture(t)
	if err := os.MkdirAll(filepath.Dir(store.path), 0o700); err != nil {
		t.Fatal(err)
	}
	broken := []byte("{ not json")
	if err := os.WriteFile(store.path, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.List(); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Fatalf("corrupt file not reported: %v", err)
	}
	if after, err := os.ReadFile(store.path); err != nil || string(after) != string(broken) {
		t.Fatal("corrupt bytes were modified")
	}
}

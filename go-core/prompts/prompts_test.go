package prompts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newStore(t *testing.T) Store {
	t.Helper()
	return NewStore(filepath.Join(t.TempDir(), "prompts.v1.json"))
}

func TestEmptyLibraryHasSchemaOneAndNoItems(t *testing.T) {
	list, err := newStore(t).List()
	if err != nil {
		t.Fatal(err)
	}
	if list.SchemaVersion != 1 || list.Revision != 0 || list.Items == nil || len(list.Items) != 0 {
		t.Fatalf("bad default: %+v", list)
	}
}

func TestSaveAddsThenUpdatesWithRevisionGuard(t *testing.T) {
	store := newStore(t)
	first, err := store.Save(nil, Draft{Name: "  周报  ", Body: "写周报"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision != 1 || len(first.Items) != 1 || first.Items[0].Draft.Name != "周报" {
		t.Fatalf("add: %+v", first)
	}
	if !validUUID(first.Items[0].ID) {
		t.Fatalf("id not a uuid: %s", first.Items[0].ID)
	}
	// A stale revision must be refused, not silently applied.
	if _, err := store.Save(nil, Draft{Name: "别的", Body: "x"}, 0); err == nil ||
		!strings.Contains(err.Error(), "已变化") {
		t.Fatalf("stale revision accepted: %v", err)
	}
	id := first.Items[0].ID
	second, err := store.Save(&id, Draft{Name: "周报", Body: "改过的正文"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if second.Revision != 2 || second.Items[0].Draft.Body != "改过的正文" {
		t.Fatalf("update: %+v", second)
	}
	missing := "00000000-0000-4000-8000-000000000000"
	if _, err := store.Save(&missing, Draft{Name: "x", Body: "y"}, 2); err == nil {
		t.Fatal("unknown id accepted")
	}
}

func TestRemoveRequiresMatchingRevision(t *testing.T) {
	store := newStore(t)
	list, err := store.Save(nil, Draft{Name: "一", Body: "正文"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Remove(list.Items[0].ID, 0); err == nil {
		t.Fatal("stale revision accepted on remove")
	}
	after, err := store.Remove(list.Items[0].ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != 2 || len(after.Items) != 0 {
		t.Fatalf("remove: %+v", after)
	}
	if _, err := store.Remove(list.Items[0].ID, 2); err == nil {
		t.Fatal("removing a missing prompt succeeded")
	}
}

func TestRefusesCredentialsAndUnsafeText(t *testing.T) {
	store := newStore(t)
	for name, draft := range map[string]Draft{
		"token":   {Name: "a", Body: "key " + "sk-" + "abcdefghijklmnop"},
		"assign":  {Name: "b", Body: "api_key" + "=" + "supersecretvalue"},
		"bearer":  {Name: "c", Body: "Authorization" + ": " + "Bearer xyz"},
		"control": {Name: "d", Body: "正文\x00坏"},
		"empty":   {Name: "e", Body: "   "},
	} {
		if _, err := store.Save(nil, draft, 0); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if _, err := os.Stat(store.library); !os.IsNotExist(err) {
		t.Fatal("refused save created the library")
	}
	// Rust trims the name before validating, so surrounding spaces are fine.
	trimmed, err := store.Save(nil, Draft{Name: " f ", Body: "正文"}, 0)
	if err != nil || trimmed.Items[0].Draft.Name != "f" {
		t.Fatalf("trimmed name: %+v %v", trimmed, err)
	}
}

func TestDuplicateNamesAreRefused(t *testing.T) {
	store := newStore(t)
	if _, err := store.Save(nil, Draft{Name: "同名", Body: "一"}, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(nil, Draft{Name: "同名", Body: "二"}, 1); err == nil {
		t.Fatal("duplicate name accepted")
	}
}

func TestCorruptLibraryIsRefusedAndLeftAlone(t *testing.T) {
	store := newStore(t)
	broken := []byte("{ not json")
	if err := os.MkdirAll(filepath.Dir(store.library), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.library, broken, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.List(); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Fatalf("corrupt library not reported: %v", err)
	}
	if _, err := store.Save(nil, Draft{Name: "x", Body: "y"}, 0); err == nil {
		t.Fatal("save overwrote a corrupt library")
	}
	current, err := os.ReadFile(store.library)
	if err != nil || string(current) != string(broken) {
		t.Fatal("corrupt bytes were modified")
	}
}

func TestStoredBytesMatchRustPrettyShape(t *testing.T) {
	store := newStore(t)
	list, err := store.Save(nil, Draft{Name: "示例", Body: "正文"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(store.library)
	if err != nil {
		t.Fatal(err)
	}
	var round List
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatalf("stored bytes are not valid JSON: %v", err)
	}
	if round.Revision != list.Revision || round.Items[0].ID != list.Items[0].ID {
		t.Fatal("stored bytes lost data")
	}
	if !strings.Contains(string(data), "\n  \"schema_version\": 1,") {
		t.Fatalf("expected two-space indent and field order:\n%s", data)
	}
}

func TestKnownPrivateShapes(t *testing.T) {
	// Fixtures are assembled at runtime so the scanner never sees a literal
	// credential shape; the shapes tested are still the real ones.
	token := func(prefix, body string) string { return prefix + body }
	samples := []string{
		token("ghp_", "abcdefghijklmnop"),
		token("sk_", "live_abcdefghijkl"),
		"password" + "=" + "hunter2",
		"https://user:" + "pa" + "ss@example.test/path",
		"see https://x.test/?" + "token" + "=" + "abc",
	}
	for _, text := range samples {
		if !KnownPrivate(text) {
			t.Fatalf("missed: %s", text)
		}
	}
	for _, text := range []string{
		"普通正文",
		"password=$ENV_PASSWORD",
		"api_key=env:API_KEY",
		"https://example.test/path?page=2",
		token("sk-", "short"),
	} {
		if KnownPrivate(text) {
			t.Fatalf("false positive: %s", text)
		}
	}
}

func TestEmptyLibraryMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/default-library.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	data, err := encode(Default())
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != strings.TrimSpace(string(want)) {
		t.Fatalf("empty library bytes differ\n--- got ---\n%s\n--- want ---\n%s", data, want)
	}
}

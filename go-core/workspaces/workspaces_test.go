package workspaces

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) (Store, Catalog, Draft) {
	t.Helper()
	store := NewStore(filepath.Join(t.TempDir(), "workspaces.json"))
	project := "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
	catalog := Catalog{
		Projects: []Choice{{ID: project, Name: "项目", Supported: true}},
		Profiles: []Choice{},
		Layouts:  []Choice{},
		Tools:    Tools(),
		Errors:   []string{},
	}
	return store, catalog, Draft{Name: "工作", ProjectID: &project, Tools: []string{}}
}

func TestSaveEditRemoveAndStaleRevision(t *testing.T) {
	store, catalog, draft := fixture(t)
	list, err := store.Save(nil, draft, 0, catalog)
	if err != nil {
		t.Fatal(err)
	}
	if list.Revision != 1 || len(list.Items) != 1 || !ValidUUID(list.Items[0].ID) {
		t.Fatalf("save: %+v", list)
	}
	if _, err := store.Save(nil, draft, 0, catalog); err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatalf("stale revision accepted: %v", err)
	}
	preview, err := store.Preview(list.Items[0].ID, 1, catalog)
	if err != nil || !preview.Steps[0].Available {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	id := list.Items[0].ID
	draft.Name = "另一空间"
	if _, err := store.Save(&id, draft, 1, catalog); err != nil {
		t.Fatal(err)
	}
	removed, err := store.Remove(id, 2)
	if err != nil || len(removed.Items) != 0 || removed.Revision != 3 {
		t.Fatalf("remove: %+v %v", removed, err)
	}
}

func TestReferencesThatCannotBeResolvedRefuseTheSave(t *testing.T) {
	store, catalog, draft := fixture(t)
	catalog.Projects[0].Supported = false
	if _, err := store.Save(nil, draft, 0, catalog); err == nil ||
		!strings.Contains(err.Error(), "引用已失效") {
		t.Fatalf("unsupported reference accepted: %v", err)
	}
	if _, err := os.Stat(store.path); !os.IsNotExist(err) {
		t.Fatal("refused save created the file")
	}
	catalog.Projects = append(catalog.Projects, catalog.Projects[0])
	steps := Steps(draft, catalog)
	if steps[0].Available || steps[0].Name != "引用身份不明确" {
		t.Fatalf("ambiguous: %+v", steps[0])
	}
}

func TestDeletedReferenceIsReportedNotSubstituted(t *testing.T) {
	store, catalog, draft := fixture(t)
	list, err := store.Save(nil, draft, 0, catalog)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Projects = []Choice{}
	preview, err := store.Preview(list.Items[0].ID, 1, catalog)
	if err != nil {
		t.Fatal(err)
	}
	if preview.Steps[0].Available || preview.Steps[0].Reason == nil ||
		!strings.Contains(*preview.Steps[0].Reason, "已删除") {
		t.Fatalf("deleted reference: %+v", preview.Steps[0])
	}
}

func TestNameAndToolRules(t *testing.T) {
	store, catalog, draft := fixture(t)
	for name, d := range map[string]Draft{
		"blank":      {Name: "   ", Tools: []string{"dim"}},
		"control":    {Name: "名字", Tools: []string{"dim"}},
		"credential": {Name: "sk-" + strings.Repeat("a", 24), Tools: []string{"dim"}},
		"empty":      {Name: "空", Tools: []string{}},
		"unknown":    {Name: "未知", Tools: []string{"nope"}},
		"duplicate":  {Name: "重复", Tools: []string{"dim", "dim"}},
	} {
		if _, err := store.Save(nil, d, 0, catalog); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	// Rust trims the name before validating, so surrounding spaces are kept out.
	trimmed, err := store.Save(nil, Draft{Name: " 带空格 ", Tools: []string{"dim"}}, 0, catalog)
	if err != nil || trimmed.Items[0].Draft.Name != "带空格" {
		t.Fatalf("trimmed: %+v %v", trimmed, err)
	}
	if _, err := store.Save(nil, draft, 1, catalog); err != nil {
		t.Fatal(err)
	}
}

func TestCorruptFileIsReportedAndLeftAlone(t *testing.T) {
	store, _, _ := fixture(t)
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

func TestStoredBytesUseSnakeCaseKeys(t *testing.T) {
	store, catalog, draft := fixture(t)
	// Rust trims the name before validating, so surrounding spaces are kept out.
	trimmed, err := store.Save(nil, Draft{Name: " 带空格 ", Tools: []string{"dim"}}, 0, catalog)
	if err != nil || trimmed.Items[0].Draft.Name != "带空格" {
		t.Fatalf("trimmed: %+v %v", trimmed, err)
	}
	if _, err := store.Save(nil, draft, 1, catalog); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded List
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !strings.Contains(string(data), "\n  \"schema_version\": 1,") {
		t.Fatalf("expected pretty snake_case:\n%s", data)
	}
	if !strings.Contains(string(data), "\"tools\": []") {
		t.Fatalf("empty tools must be an array:\n%s", data)
	}
}

func TestDefaultCatalogReportsMissingSources(t *testing.T) {
	catalog := DefaultCatalog()
	if len(catalog.Tools) != 26 {
		t.Fatalf("tools=%d", len(catalog.Tools))
	}
	if len(catalog.Errors) != 3 {
		t.Fatalf("errors=%v", catalog.Errors)
	}
	for _, error := range catalog.Errors {
		if !strings.HasSuffix(error, "。") {
			t.Fatalf("error line lost its period: %q", error)
		}
	}
}

func TestEmptyListMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/default-list.json")
	if err != nil {
		t.Fatalf("golden missing (it is tracked in the repository, so its absence means a broken checkout, not an unsupported platform): %v", err)
	}
	data, err := json.MarshalIndent(Default(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != strings.TrimSpace(string(want)) {
		t.Fatalf("empty list bytes differ\n--- got ---\n%s\n--- want ---\n%s", data, want)
	}
}

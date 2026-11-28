package chiefresource

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMatchesTheRustWireContract(t *testing.T) {
	want, err := os.ReadFile("testdata/snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "resources.json")
	profile := Profile{
		ID:   "11111111-1111-1111-1111-111111111111",
		Name: "planner",
		Role: RoleSpec{
			Name:                 "planner",
			RequiredCapabilities: []string{"plan"},
			GrantedScopes:        []string{"project"},
		},
		Runtime:     RuntimeSpec{Name: "local", Capabilities: []string{"plan"}, MaxConcurrency: 4},
		Model:       ModelSpec{Name: "demo", Capabilities: []string{"plan"}},
		MemoryScope: "project",
	}
	snapshot := Snapshot{SchemaVersion: 1, Revision: 3, Profiles: []Profile{profile}}
	payload, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(struct {
		Snapshot Snapshot `json:"snapshot"`
	}{Snapshot: loaded}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buffer.Bytes(), want) {
		t.Fatalf("snapshot differs\n--- got ---\n%s\n--- want ---\n%s", buffer.String(), want)
	}
}

func TestLoadDistinguishesMissingAndInvalidSnapshots(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "resources.json")
	loaded, err := Load(path)
	if err != nil || loaded.SchemaVersion != 1 || loaded.Revision != 0 || loaded.Profiles == nil || len(loaded.Profiles) != 0 {
		t.Fatalf("missing file: %+v %v", loaded, err)
	}
	cases := map[string]string{
		"broken JSON":      "{not json",
		"trailing data":    `{"schema_version":1,"revision":0,"profiles":[]} {}`,
		"missing revision": `{"schema_version":1,"profiles":[]}`,
		"null profiles":    `{"schema_version":1,"revision":0,"profiles":null}`,
		"unknown field":    `{"schema_version":1,"revision":0,"profiles":[],"extra":true}`,
		"oversize":         strings.Repeat(" ", maxBytes+1),
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			assertReadOnly(t, path, []byte(text))
		})
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := Load(link); err == nil {
		t.Fatal("loaded a symlink")
	}
}

func TestLoadRequiresCompatibleResources(t *testing.T) {
	for _, change := range []string{"runtime", "model", "memory scope", "duplicate capability"} {
		t.Run(change, func(t *testing.T) {
			profile := Profile{
				ID: "22222222-2222-2222-2222-222222222222", Name: "planner",
				Role:        RoleSpec{Name: "planner", RequiredCapabilities: []string{"plan"}, GrantedScopes: []string{"project"}},
				Runtime:     RuntimeSpec{Name: "local", Capabilities: []string{"plan"}, MaxConcurrency: 1},
				Model:       ModelSpec{Name: "demo", Capabilities: []string{"plan"}},
				MemoryScope: "project",
			}
			switch change {
			case "runtime":
				profile.Runtime.Capabilities = []string{}
			case "model":
				profile.Model.Capabilities = []string{}
			case "memory scope":
				profile.MemoryScope = "other-project"
			case "duplicate capability":
				profile.Role.RequiredCapabilities = []string{"plan", "plan"}
			}
			payload, err := json.Marshal(Snapshot{SchemaVersion: 1, Profiles: []Profile{profile}})
			if err != nil {
				t.Fatal(err)
			}
			assertReadOnly(t, filepath.Join(t.TempDir(), "resources.json"), payload)
		})
	}
}

func assertReadOnly(t *testing.T, path string, payload []byte) {
	t.Helper()
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if typed, ok := err.(Error); !ok || typed.Code != "read_only" {
		t.Fatalf("expected read_only, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, payload) {
		t.Fatalf("resource file changed: %v", err)
	}
}

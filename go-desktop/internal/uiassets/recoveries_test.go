package uiassets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/skillspackage"
)

func TestSkillsPackageRecoveriesCommand(t *testing.T) {
	if !skillDesktopGate(t) {
		return
	}
	api := fixtureAPI(t, 0)
	home := t.TempDir()
	if response := postCommand(t, api, `{"cmd":"skills_package_recoveries","args":{}}`); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing store: %d", response.Code)
	}
	api.SkillPackages = skillspackage.NewStore(home)
	response := postCommand(t, api, `{"cmd":"skills_package_recoveries","args":{}}`)
	if response.Code != http.StatusOK || strings.TrimSpace(response.Body.String()) != "[]" {
		t.Fatalf("empty: %d %s", response.Code, response.Body.String())
	}
	// A receipt for a live fixture tree must read back as applied.
	live := filepath.Join(home, ".agents", "skills", "fixture")
	if err := os.MkdirAll(live, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(live, "SKILL.md"), []byte("---\nname: fixture\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	revision := skillRevision(t, live)
	id := "11111111-1111-4111-8111-111111111111"
	records := filepath.Join(home, ".agents", ".agentisland-skill-installs", id)
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(records, "receipt.json"), []byte(`{"schema":1,"id":"`+id+`","name":"fixture","created_ms":1,"after":"`+revision+`","target":"codex"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	response = postCommand(t, api, `{"cmd":"skills_package_recoveries","args":{}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("recoveries: %d %s", response.Code, response.Body.String())
	}
	var rows []skillspackage.Recovery
	if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("rows: %s %v", response.Body.String(), err)
	}
	if rows[0].State != "applied" || rows[0].Name != "fixture" || rows[0].Target == nil {
		t.Fatalf("row: %+v", rows[0])
	}
}

func TestSkillsPackageRestorePreviewCommand(t *testing.T) {
	if !skillDesktopGate(t) {
		return
	}
	api := fixtureAPI(t, 0)
	home := t.TempDir()
	api.SkillPackages = skillspackage.NewStore(home)
	live := filepath.Join(home, ".agents", "skills", "fixture")
	if err := os.MkdirAll(live, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(live, "SKILL.md"), []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hash := skillRevision(t, live)
	id := "11111111-1111-4111-8111-111111111111"
	path := filepath.Join(home, ".agents", ".agentisland-skill-installs", id)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "receipt.json"), []byte(`{"schema":1,"id":"`+id+`","name":"fixture","created_ms":1,"after":"`+hash+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	response := postCommand(t, api, `{"cmd":"skills_package_recoveries","args":{}}`)
	var rows []skillspackage.Recovery
	if err := json.Unmarshal(response.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("records: %s (%v)", response.Body.String(), err)
	}
	request := func(revision string) *httptest.ResponseRecorder {
		return postCommand(t, api, `{"cmd":"skills_package_restore_preview","args":{"id":"`+id+`","revision":"`+revision+`"}}`)
	}
	response = request(rows[0].Revision)
	var got skillspackage.Preview
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || response.Code != http.StatusOK || got.Action != "remove" || got.PlanID != rows[0].Revision || len(got.Changes) != 1 || got.Changes[0].Path != "SKILL.md" {
		t.Fatalf("restore preview: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	if response := request("stale"); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "恢复对象已变化") {
		t.Fatalf("stale preview: %d %s", response.Code, response.Body.String())
	}
}

func skillRevision(t *testing.T, root string) string {
	t.Helper()
	tree, err := skillspackage.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	return tree.Revision
}

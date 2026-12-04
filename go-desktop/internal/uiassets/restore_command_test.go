package uiassets

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentisland.local/core/skillspackage"
)

func TestSkillsPackageRestoreCommandMovesThePackageOnce(t *testing.T) {
	if !skillDesktopInstallGate(t) {
		return
	}
	api := fixtureAPI(t, 0)
	home := t.TempDir()
	api.SkillPackages = skillspackage.NewStore(home)
	live := filepath.Join(home, ".agents", "skills", "fixture")
	if err := os.MkdirAll(live, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(live, "SKILL.md"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	hash := skillRevision(t, live)
	id := "11111111-1111-4111-8111-111111111111"
	records := filepath.Join(home, ".agents", ".agentisland-skill-installs", id)
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	receipt := "{\"schema\":1,\"id\":\"" + id + "\",\"name\":\"fixture\",\"created_ms\":1,\"after\":\"" + hash + "\"}"
	if err := os.WriteFile(filepath.Join(records, "receipt.json"), []byte(receipt), 0o600); err != nil {
		t.Fatal(err)
	}
	if response := postCommand(t, api, "{\"cmd\":\"skills_package_restore\",\"args\":{}}"); response.Code != http.StatusBadRequest {
		t.Fatalf("missing arguments: %d %s", response.Code, response.Body.String())
	}
	rows, err := api.SkillPackages.Recoveries()
	if err != nil || len(rows) != 1 {
		t.Fatalf("recoveries: %+v %v", rows, err)
	}
	body := "{\"cmd\":\"skills_package_restore\",\"args\":{\"id\":\"" + id + "\",\"revision\":\"" + rows[0].Revision + "\"}}"
	response := postCommand(t, api, body)
	var applied skillspackage.Applied
	if err := json.Unmarshal(response.Body.Bytes(), &applied); err != nil || response.Code != http.StatusOK || applied.ID != id || !strings.Contains(applied.Notice, "技能目录已恢复") {
		t.Fatalf("restore: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	if _, err := os.Stat(filepath.Join(records, "package", "SKILL.md")); err != nil {
		t.Fatalf("package was not retained: %v", err)
	}
	if _, err := os.Stat(live); !os.IsNotExist(err) {
		t.Fatalf("first installation still live: %v", err)
	}
	response = postCommand(t, api, body)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "恢复对象已变化") {
		t.Fatalf("replay: %d %s", response.Code, response.Body.String())
	}
}

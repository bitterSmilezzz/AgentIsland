package uiassets

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/skillspackage"
)

func TestSkillsPackageTrashCommandsMoveTheRecord(t *testing.T) {
	if !skillDesktopInstallGate(t) {
		return
	}
	api := fixtureAPI(t, 0)
	home := t.TempDir()
	if response := postCommand(t, api, "{\"cmd\":\"skills_package_trash_preview\",\"args\":{\"id\":\"x\"}}"); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing store: %d", response.Code)
	}
	api.SkillPackages = skillspackage.NewStore(home)
	source := filepath.Join(home, "source")
	if err := os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("---\nname: sample\ndescription: Sample.\n---\nBody.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	plan, err := api.SkillPackages.PreviewDirectory(source, skillspackage.ToolCodex, now)
	if err != nil {
		t.Fatal(err)
	}
	applied, err := api.SkillPackages.Apply(plan.PlanID, now)
	if err != nil {
		t.Fatal(err)
	}
	body := "{\"cmd\":\"skills_package_trash_preview\",\"args\":{\"id\":\"" + applied.ID + "\"}}"
	response := postCommand(t, api, body)
	var preview skillspackage.Preview
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || response.Code != http.StatusOK || preview.Action != "trash" || preview.ChangeCount == 0 {
		t.Fatalf("trash preview: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	body = "{\"cmd\":\"skills_package_trash\",\"args\":{\"planId\":\"" + preview.PlanID + "\"}}"
	response = postCommand(t, api, body)
	var result skillspackage.Applied
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || response.Code != http.StatusOK || result.ID != applied.ID {
		t.Fatalf("trash: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	entries, err := os.ReadDir(filepath.Join(home, ".Trash"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("trash entries: %v (%v)", entries, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", ".agentisland-skill-installs", applied.ID)); !os.IsNotExist(err) {
		t.Fatalf("record still present: %v", err)
	}

	response = postCommand(t, api, "{\"cmd\":\"skills_package_trash\",\"args\":{\"planId\":\""+preview.PlanID+"\"}}")
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "清理预览已失效") {
		t.Fatalf("replay: %d %s", response.Code, response.Body.String())
	}
}

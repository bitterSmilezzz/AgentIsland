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

func TestSkillsPackageEditCommands(t *testing.T) {
	if !skillDesktopInstallGate(t) {
		return
	}
	api := fixtureAPI(t, 0)
	home := t.TempDir()
	if response := postCommand(t, api, "{\"cmd\":\"skills_package_edit_read\",\"args\":{\"id\":\"x\",\"generation\":\"y\"}}"); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing store: %d", response.Code)
	}
	api.SkillPackages = skillspackage.NewStore(home)
	skill := filepath.Join(home, ".agents", "skills", "sample")
	if err := os.MkdirAll(skill, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: sample\ndescription: Sample.\n---\nBody.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inventory := postCommand(t, api, "{\"cmd\":\"skills_package_inventory\",\"args\":{}}")
	var parsed skillspackage.Inventory
	if err := json.Unmarshal(inventory.Body.Bytes(), &parsed); err != nil || len(parsed.Entries) != 1 {
		t.Fatalf("inventory: %s (%v)", inventory.Body.String(), err)
	}
	body := "{\"cmd\":\"skills_package_edit_read\",\"args\":{\"id\":\"" + parsed.Entries[0].ID + "\",\"generation\":\"" + parsed.Generation + "\"}}"
	response := postCommand(t, api, body)
	var document skillspackage.EditDocument
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil || response.Code != http.StatusOK || document.Name != "sample" || document.Body != "Body.\n" {
		t.Fatalf("edit read: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	previewBody := "{\"cmd\":\"skills_package_edit_preview\",\"args\":{\"ticket\":\"" + document.Ticket + "\",\"body\":\" Draft.\\n\"}}"
	response = postCommand(t, api, previewBody)
	var preview skillspackage.EditPreview
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || response.Code != http.StatusOK || preview.After != " Draft.\n" || preview.Preview.Action != "edit" {
		t.Fatalf("edit preview: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	response = postCommand(t, api, "{\"cmd\":\"skills_package_edit_close\",\"args\":{\"ticket\":\""+document.Ticket+"\"}}")
	if response.Code != http.StatusOK {
		t.Fatalf("edit close: %d %s", response.Code, response.Body.String())
	}
	response = postCommand(t, api, previewBody)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "编辑已关闭") {
		t.Fatalf("closed preview: %d %s", response.Code, response.Body.String())
	}
}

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

func TestSkillsPackageApplyCancelAndSyncCommands(t *testing.T) {
	if !skillDesktopInstallGate(t) {
		return
	}
	api := fixtureAPI(t, 0)
	home := t.TempDir()
	if response := postCommand(t, api, "{\"cmd\":\"skills_package_apply\",\"args\":{\"planId\":\"x\"}}"); response.Code != http.StatusServiceUnavailable {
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
	preview, err := api.SkillPackages.PreviewDirectory(source, skillspackage.ToolCodex, now)
	if err != nil {
		t.Fatal(err)
	}
	response := postCommand(t, api, "{\"cmd\":\"skills_package_apply\",\"args\":{\"planId\":\""+preview.PlanID+"\"}}")
	var applied skillspackage.Applied
	if err := json.Unmarshal(response.Body.Bytes(), &applied); err != nil || response.Code != http.StatusOK || applied.Name != "sample" {
		t.Fatalf("apply: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "sample", "SKILL.md")); err != nil {
		t.Fatalf("installed target missing: %v", err)
	}
	response = postCommand(t, api, "{\"cmd\":\"skills_package_apply\",\"args\":{\"planId\":\""+preview.PlanID+"\"}}")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("replay: %d %s", response.Code, response.Body.String())
	}

	if err := os.WriteFile(filepath.Join(source, "extra.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := api.SkillPackages.PreviewDirectory(source, skillspackage.ToolCodex, now+10)
	if err != nil {
		t.Fatal(err)
	}
	response = postCommand(t, api, "{\"cmd\":\"skills_package_cancel\",\"args\":{\"planId\":\""+second.PlanID+"\"}}")
	if response.Code != http.StatusOK {
		t.Fatalf("cancel: %d %s", response.Code, response.Body.String())
	}
	response = postCommand(t, api, "{\"cmd\":\"skills_package_apply\",\"args\":{\"planId\":\""+second.PlanID+"\"}}")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("cancelled apply: %d %s", response.Code, response.Body.String())
	}

	inventory := postCommand(t, api, "{\"cmd\":\"skills_package_inventory\",\"args\":{}}")
	var parsed skillspackage.Inventory
	if err := json.Unmarshal(inventory.Body.Bytes(), &parsed); err != nil || len(parsed.Entries) != 1 {
		t.Fatalf("inventory: %s (%v)", inventory.Body.String(), err)
	}
	entry := parsed.Entries[0]
	body := "{\"cmd\":\"skills_package_sync_preview\",\"args\":{\"id\":\"" + entry.ID + "\",\"generation\":\"" + parsed.Generation + "\",\"target\":\"claude\"}}"
	response = postCommand(t, api, body)
	var preview2 skillspackage.Preview
	if err := json.Unmarshal(response.Body.Bytes(), &preview2); err != nil || response.Code != http.StatusOK || preview2.Source == nil || *preview2.Source != skillspackage.ToolCodex {
		t.Fatalf("sync preview: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	response = postCommand(t, api, "{\"cmd\":\"skills_package_sync_preview\",\"args\":{\"id\":\""+entry.ID+"\",\"generation\":\""+parsed.Generation+"\",\"target\":\"other\"}}")
	if response.Code != http.StatusBadRequest || strings.TrimSpace(response.Body.String()) != "技能同步目标不受支持" {
		t.Fatalf("bad tool: %d %s", response.Code, response.Body.String())
	}
}

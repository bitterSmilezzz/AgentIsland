package uiassets

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"agentisland.local/core/skillspackage"
)

func TestSkillsPackageInventoryCommand(t *testing.T) {
	if !skillDesktopGate(t) {
		return
	}
	api := fixtureAPI(t, 0)
	home := t.TempDir()
	directory := filepath.Join(home, ".agents", "skills", "sample")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "SKILL.md"), []byte("---\nname: sample\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if response := postCommand(t, api, `{"cmd":"skills_package_inventory","args":{}}`); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing store: %d", response.Code)
	}
	api.SkillPackages = skillspackage.NewStore(home)
	response := postCommand(t, api, `{"cmd":"skills_package_inventory","args":{}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("inventory: %d %s", response.Code, response.Body.String())
	}
	var inventory skillspackage.Inventory
	if err := json.Unmarshal(response.Body.Bytes(), &inventory); err != nil {
		t.Fatal(err)
	}
	if len(inventory.Entries) != 1 || inventory.Entries[0].Name != "sample" || !inventory.Entries[0].Available {
		t.Fatalf("entry: %+v", inventory.Entries)
	}
	if len(inventory.Generation) != 36 {
		t.Fatalf("generation: %q", inventory.Generation)
	}
}

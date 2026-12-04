package uiassets

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"agentisland.local/core/skillspackage"
)

type fakePicker struct {
	path   string
	chosen bool
	err    error
	calls  int
}

func (f *fakePicker) PickDirectory(string, string) (string, bool, error) {
	f.calls++
	return f.path, f.chosen, f.err
}

func TestSkillsPackageChooseCommand(t *testing.T) {
	if !skillDesktopInstallGate(t) {
		return
	}
	api := fixtureAPI(t, 0)
	home := t.TempDir()
	api.SkillPackages = skillspackage.NewStore(home)
	response := postCommand(t, api, "{\"cmd\":\"skills_package_choose\",\"args\":{}}")
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing picker: %d", response.Code)
	}
	picker := &fakePicker{}
	api.SkillPicker = picker
	response = postCommand(t, api, "{\"cmd\":\"skills_package_choose\",\"args\":{}}")
	if response.Code != http.StatusOK || response.Body.String() != "null\n" || picker.calls != 1 {
		t.Fatalf("cancelled: %d %s (calls %d)", response.Code, response.Body.String(), picker.calls)
	}
	picker.path = filepath.Join(home, "source")
	picker.chosen = true
	if err := os.MkdirAll(picker.path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(picker.path, "SKILL.md"), []byte("---\nname: sample\ndescription: Sample.\n---\nBody.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	response = postCommand(t, api, "{\"cmd\":\"skills_package_choose\",\"args\":{\"target\":\"claude\"}}")
	var preview skillspackage.Preview
	if err := json.Unmarshal(response.Body.Bytes(), &preview); err != nil || response.Code != http.StatusOK || preview.Name != "sample" || preview.Target == nil || *preview.Target != skillspackage.ToolClaude {
		t.Fatalf("preview: %d %s (%v)", response.Code, response.Body.String(), err)
	}
	picker.err = errors.New("panel failed")
	response = postCommand(t, api, "{\"cmd\":\"skills_package_choose\",\"args\":{}}")
	if response.Code != http.StatusBadRequest || response.Body.String() != "panel failed" {
		t.Fatalf("picker error: %d %s", response.Code, response.Body.String())
	}
	picker.err = nil
	response = postCommand(t, api, "{\"cmd\":\"skills_package_choose\",\"args\":{\"target\":\"other\"}}")
	if response.Code != http.StatusBadRequest || response.Body.String() != "技能安装目标不受支持" {
		t.Fatalf("bad target: %d %s", response.Code, response.Body.String())
	}
}

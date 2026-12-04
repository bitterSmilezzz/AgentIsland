package uiassets

import (
	"net/http"
	"strings"
	"testing"

	"agentisland.local/core/skillspackage"
)

// unsupportedMessage is the sentinel's own text. Asserting it keeps the gate from
// accepting any 503 — a nil store also answers 503, and that would hide a real
// wiring bug behind the platform refusal.
// Derived from the sentinel rather than copied: a text change in core must not
// silently turn every gated desktop test red.
var unsupportedMessage = skillspackage.ErrUnsupportedPlatform.Error()

// skillDesktopGate is the platform contract for skills-package command tests.
//
// The capability is read from the core predicates, not inferred from a probe:
// Recoveries only needs the file layer, so probing it would let a platform with
// the layer but without install support through, and the install tests would then
// fail further down instead of here.
func skillDesktopGate(t *testing.T) bool {
	t.Helper()
	if skillspackage.FileLayerAvailable() {
		return true
	}
	assertSkillCommandPlatform(t, `{"cmd":"skills_package_inventory","args":{}}`)
	return false
}

// skillDesktopInstallGate is the same contract for commands that also need the
// install capability (darwin only).
func skillDesktopInstallGate(t *testing.T) bool {
	t.Helper()
	if !skillDesktopGate(t) {
		return false
	}
	if skillspackage.InstallAvailable() {
		return true
	}
	assertSkillCommandPlatform(t, `{"cmd":"skills_package_apply","args":{"planId":"missing"}}`)
	return false
}

// assertSkillCommandPlatform installs a real store, so the answer can only come
// from the platform: 503 plus the sentinel text is the documented refusal.
func assertSkillCommandPlatform(t *testing.T, command string) {
	t.Helper()
	api := fixtureAPI(t, 0)
	api.SkillPackages = skillspackage.NewStore(t.TempDir())
	response := postCommand(t, api, command)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), unsupportedMessage) {
		t.Fatalf("an unsupported platform must answer 503 with the documented message, got %d: %s", response.Code, response.Body.String())
	}
}

// TestSkillCommandRefusesWithDocumentedStatusOnUnsupportedPlatform pins the mapping
// every gated test depends on, in both directions.
//
// Without it the gates could pass on any 503, including the one a nil store
// returns, and a real wiring regression would go unnoticed.
func TestSkillCommandRefusesWithDocumentedStatusOnUnsupportedPlatform(t *testing.T) {
	api := fixtureAPI(t, 0)
	api.SkillPackages = nil
	response := postCommand(t, api, `{"cmd":"skills_package_inventory","args":{}}`)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("a nil store must answer 503, got %d", response.Code)
	}
	if strings.Contains(response.Body.String(), unsupportedMessage) {
		t.Fatalf("a nil store must not borrow the platform message: %s", response.Body.String())
	}
}

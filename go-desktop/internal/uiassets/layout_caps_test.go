package uiassets

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

type fakeLayoutAccess struct {
	caps  LayoutCapabilities
	err   error
	opens int
}

func (f *fakeLayoutAccess) Capabilities() LayoutCapabilities { return f.caps }

func (f *fakeLayoutAccess) OpenPermissions() error {
	f.opens++
	return f.err
}

func TestWindowLayoutCapabilitiesPassThrough(t *testing.T) {
	api := fixtureAPI(t, 0)
	if response := postCommand(t, api, `{"cmd":"window_layout_capabilities","args":{}}`); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing native surface: %d", response.Code)
	}
	reason := "需要辅助功能权限，用于调整你选择的工具窗口"
	access := &fakeLayoutAccess{caps: LayoutCapabilities{Supported: true, Reason: &reason}}
	api.LayoutAccess = access
	response := postCommand(t, api, `{"cmd":"window_layout_capabilities","args":{}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("capabilities: %d %s", response.Code, response.Body.String())
	}
	var got LayoutCapabilities
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || got.Supported != access.caps.Supported || got.PermissionGranted != access.caps.PermissionGranted {
		t.Fatalf("capability wire shape: %s %v", response.Body.String(), err)
	}
	if got.Reason == nil || *got.Reason != reason || got.PermissionGranted {
		t.Fatalf("denied permission must stay denied: %+v", got)
	}
}

func TestWindowLayoutOpenPermissionsReportsFailures(t *testing.T) {
	api := fixtureAPI(t, 0)
	access := &fakeLayoutAccess{}
	api.LayoutAccess = access
	response := postCommand(t, api, `{"cmd":"window_layout_open_permissions","args":{}}`)
	if response.Code != http.StatusOK || access.opens != 1 {
		t.Fatalf("open: %d %s", response.Code, response.Body.String())
	}
	access.err = errors.New("系统设置打开失败")
	response = postCommand(t, api, `{"cmd":"window_layout_open_permissions","args":{}}`)
	if response.Code != http.StatusInternalServerError || !contains(response.Body.String(), "系统设置打开失败") {
		t.Fatalf("failure: %d %s", response.Code, response.Body.String())
	}
}

func contains(text, needle string) bool {
	for i := 0; i+len(needle) <= len(text); i++ {
		if text[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

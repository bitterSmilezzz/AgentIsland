//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework ApplicationServices
#include <ApplicationServices/ApplicationServices.h>
static int agentislandTrusted(void) { return AXIsProcessTrusted() ? 1 : 0; }
*/
import "C"

import (
	"errors"
	"os/exec"

	"agentisland.local/desktop/internal/uiassets"
)

// macLayoutAccess reads the real accessibility trust state. It does not
// prompt: the UI asks the user to grant access via System Settings first.
type macLayoutAccess struct{}

var _ uiassets.LayoutAccess = macLayoutAccess{}

func (macLayoutAccess) Capabilities() uiassets.LayoutCapabilities {
	trusted := C.agentislandTrusted() != 0
	caps := uiassets.LayoutCapabilities{Supported: true, PermissionGranted: trusted}
	if !trusted {
		reason := "需要辅助功能权限，用于调整你选择的工具窗口"
		caps.Reason = &reason
	}
	return caps
}

func newLayoutAccess() uiassets.LayoutAccess { return macLayoutAccess{} }

func (macLayoutAccess) OpenPermissions() error {
	err := exec.Command("/usr/bin/open", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility").Run()
	if err == nil {
		return nil
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		return errors.New("系统设置打开失败")
	}
	return errors.New("无法打开系统设置")
}

//go:build !darwin

package main

import (
	"errors"

	"agentisland.local/desktop/internal/uiassets"
)

type unsupportedLayoutAccess struct{}

var _ uiassets.LayoutAccess = unsupportedLayoutAccess{}

func (unsupportedLayoutAccess) Capabilities() uiassets.LayoutCapabilities {
	reason := "当前平台尚未接入窗口排列"
	return uiassets.LayoutCapabilities{Reason: &reason}
}

func (unsupportedLayoutAccess) OpenPermissions() error {
	return errors.New("当前平台尚未接入窗口排列")
}

func newLayoutAccess() uiassets.LayoutAccess { return unsupportedLayoutAccess{} }

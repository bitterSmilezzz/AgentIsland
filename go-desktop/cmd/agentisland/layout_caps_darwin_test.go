//go:build darwin

package main

import "testing"

func TestMacLayoutAccessReportsItsRealState(t *testing.T) {
	caps := newLayoutAccess().Capabilities()
	if !caps.Supported {
		t.Fatal("macOS must report window layout support")
	}
	if !caps.PermissionGranted && (caps.Reason == nil || *caps.Reason == "") {
		t.Fatal("a denied permission must explain itself")
	}
	if caps.PermissionGranted && caps.Reason != nil {
		t.Fatal("a granted permission must not carry a refusal reason")
	}
}

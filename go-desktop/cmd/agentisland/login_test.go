package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeLaunchctl(t *testing.T, dir string) (string, string) {
	t.Helper()
	script := filepath.Join(dir, "launchctl")
	log := filepath.Join(dir, "calls")
	body := "#!/bin/sh\necho \"$@\" >> \"" + log + "\"\n" +
		"case \"$1\" in\n" +
		"  bootstrap) test \"$FAIL_BOOTSTRAP\" = 1 && exit 3 ;;\n" +
		"  bootout) test \"$FAIL_BOOTOUT\" = 1 && exit 3 ;;\n" +
		"esac\nexit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, log
}

func TestLaunchdLoginEnableDisableAndReadback(t *testing.T) {
	if !launchdGate(t) {
		return
	}
	dir := t.TempDir()
	script, log := fakeLaunchctl(t, dir)
	login := newLaunchdLogin(filepath.Join(dir, "agents"), script)
	if login.IsEnabled() {
		t.Fatal("a missing plist must report disabled")
	}
	if err := login.Set(true); err != nil {
		t.Fatal(err)
	}
	if !login.IsEnabled() {
		t.Fatal("enable did not register the agent")
	}
	plist, err := os.ReadFile(login.path())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"dev.agentisland.autostart", "<true/>", "ProgramArguments"} {
		if !strings.Contains(string(plist), want) {
			t.Fatalf("plist missing %q: %s", want, plist)
		}
	}
	calls, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(calls), "bootstrap gui/") {
		t.Fatalf("bootstrap call missing: %s %v", calls, err)
	}
	if err := login.Set(false); err != nil {
		t.Fatal(err)
	}
	if login.IsEnabled() {
		t.Fatal("disable left a registration behind")
	}
	calls, _ = os.ReadFile(log)
	if !strings.Contains(string(calls), "bootout gui/") {
		t.Fatalf("bootout call missing: %s", calls)
	}
}

func TestLaunchdLoginNeverClaimsARefusedRegistration(t *testing.T) {
	if !launchdGate(t) {
		return
	}
	dir := t.TempDir()
	script, _ := fakeLaunchctl(t, dir)
	t.Setenv("FAIL_BOOTSTRAP", "1")
	login := newLaunchdLogin(filepath.Join(dir, "agents"), script)
	if err := login.Set(true); err == nil {
		t.Fatal("a refused bootstrap must return an error")
	}
	if login.IsEnabled() {
		t.Fatal("a refused bootstrap must not look enabled")
	}
	t.Setenv("FAIL_BOOTSTRAP", "0")
	t.Setenv("FAIL_BOOTOUT", "1")
	if err := login.Set(true); err != nil {
		t.Fatal(err)
	}
	if err := login.Set(false); err == nil {
		t.Fatal("a refused bootout must return an error")
	}
	if !login.IsEnabled() {
		t.Fatal("a failed unregister must stay visible as enabled")
	}
}

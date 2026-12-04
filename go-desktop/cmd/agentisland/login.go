package main

import (
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// launchdLogin implements login items with a user LaunchAgent. The plist is
// the observable registration: a failed bootstrap removes it, a failed
// bootout keeps it, so IsEnabled always answers what the system actually has.
type launchdLogin struct {
	dir       string
	launchctl string
	label     string
	uid       string
}

const launchdLabel = "dev.agentisland.autostart"

func loginAgentsDir(explicit string) string {
	if explicit != "" {
		return explicit
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "LaunchAgents")
}

func newLaunchdLogin(dir, launchctl string) launchdLogin {
	return launchdLogin{dir: dir, launchctl: launchctl, label: launchdLabel, uid: strconv.Itoa(os.Getuid())}
}

func (l launchdLogin) path() string {
	return filepath.Join(l.dir, l.label+".plist")
}

func (l launchdLogin) IsEnabled() bool {
	info, err := os.Lstat(l.path())
	return err == nil && info.Mode().IsRegular()
}

func (l launchdLogin) Set(enabled bool) error {
	if enabled {
		return l.enable()
	}
	return l.disable()
}

func (l launchdLogin) enable() error {
	// The guard runs before the plist is written: on a platform without launchctl
	// there is nothing to register, and leaving the file behind would make
	// IsEnabled report an item that was never bootstrapped.
	if !launchdAvailable() {
		return errLaunchdUnsupported
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	plist := fmt.Sprintf(plistFormat, l.label, html.EscapeString(executable))
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(l.dir, ".agentisland-login-*.plist")
	if err != nil {
		return err
	}
	tempPath := temporary.Name()
	defer os.Remove(tempPath)
	if _, err := temporary.WriteString(plist); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(0o644); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(tempPath, l.path()); err != nil {
		return err
	}
	if err := l.run("bootstrap", "gui/"+l.uid, l.path()); err != nil {
		// Do not claim an enabled item the system refused to register.
		_ = os.Remove(l.path())
		return err
	}
	return nil
}

func (l launchdLogin) disable() error {
	if !l.IsEnabled() {
		return nil
	}
	if err := l.run("bootout", "gui/"+l.uid, l.path()); err != nil {
		// The service may still be registered; keep the plist so readback is true.
		return err
	}
	return os.Remove(l.path())
}

// errLaunchdUnsupported marks the platform limit for the login-item lifecycle.
// launchctl is a macOS binary: on any other platform the exec would fail with
// "executable file not found in %PATH%", which reads like a broken install
// rather than a platform that has no launchd at all.
var errLaunchdUnsupported = errors.New("当前平台尚未接入登录项开机自启")

// launchdAvailable reports whether launchctl exists here. Product guard and test
// gate read this one predicate, so the other branch is reachable in a test.
func launchdAvailable() bool { return runtime.GOOS == "darwin" }

func (l launchdLogin) run(args ...string) error {
	if !launchdAvailable() {
		return errLaunchdUnsupported
	}
	if l.launchctl == "" {
		return errors.New("launchctl is unavailable")
	}
	output, err := exec.Command(l.launchctl, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}

const plistFormat = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array><string>%s</string></array>
  <key>RunAtLoad</key><true/>
</dict></plist>
`

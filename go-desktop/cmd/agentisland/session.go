package main

import (
	"errors"
	"os/exec"
	"runtime"

	"agentisland.local/core/agents"
)

// openApplication runs the LaunchServices handoff. A test replaces it so the
// argv this build would hand to /usr/bin/open is observable without launching
// a desktop app.
var openApplication = func(name string, args ...string) error {
	return exec.Command(name, args...).Run()
}

// systemOpen is the macOS LaunchServices entry point. It is named separately so
// a test can assert the exact executable this build hands the request to.
const systemOpen = "/usr/bin/open"

// errSessionHandoffUnsupported marks the platform limit rather than an input
// problem. It is a value so a test can assert it with errors.Is instead of
// matching the message — the handoff needs /usr/bin/open, which only macOS has.
var errSessionHandoffUnsupported = errors.New("当前平台尚未接入工具会话跳转")

// sessionHandoffAvailable reports whether /usr/bin/open exists here. The product
// guard and the test gate read this one predicate, so a test can flip it and
// exercise the other branch without pretending to be another operating system.
func sessionHandoffAvailable() bool { return runtime.GOOS == "darwin" }

func launchSession(target agents.Target) error {
	// The platform is judged first. "/usr/bin/open" is the handoff itself: without
	// it no target can be opened, whatever the caller passed. Judging the bundle
	// first would report "no desktop app" for a build that cannot hand off at all,
	// which points the operator at the wrong problem.
	//
	// TestLaunchSessionRefusesTargetsWithoutABundle still holds its exact-wording
	// assertion under runtime.GOOS == "darwin" only, so the two contracts do not
	// collide: on macOS the bundle is the reason, elsewhere the platform is.
	//
	// A local overlay can flip sessionHandoffAvailable but cannot change runtime.GOOS,
	// so TestLaunchSessionRefusesTargetsWithoutABundle still takes its darwin branch
	// (it guards the exact wording with runtime.GOOS == "darwin") and reports a
	// mismatch under that simulation. That failure is an artifact of the simulation,
	// not of the product: on a real non-darwin build the guard is false there too,
	// and the case passes. Its Windows result therefore rests on the native receipt.
	if !sessionHandoffAvailable() {
		return errSessionHandoffUnsupported
	}
	if target.BundleID == nil {
		return errors.New("此智能体没有可打开的桌面应用")
	}
	args := []string{"-b", *target.BundleID}
	if target.URL != nil {
		args = append(args, *target.URL)
	}
	if err := openApplication(systemOpen, args...); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return errors.New("应用打开失败，请确认工具已安装")
		}
		return errors.New("无法打开智能体应用")
	}
	return nil
}

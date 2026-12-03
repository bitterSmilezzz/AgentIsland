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

func launchSession(target agents.Target) error {
	if runtime.GOOS != "darwin" {
		return errors.New("当前平台尚未接入工具会话跳转")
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

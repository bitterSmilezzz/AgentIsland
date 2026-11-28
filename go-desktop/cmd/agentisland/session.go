package main

import (
	"errors"
	"os/exec"
	"runtime"

	"agentisland.local/core/agents"
)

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
	if err := exec.Command("/usr/bin/open", args...).Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return errors.New("应用打开失败，请确认工具已安装")
		}
		return errors.New("无法打开智能体应用")
	}
	return nil
}

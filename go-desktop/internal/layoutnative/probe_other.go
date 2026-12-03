//go:build !darwin

package layoutnative

import (
	"errors"

	"agentisland.local/core/agents"
)

func Trusted() bool { return false }

func Enumerate(profiles []agents.AgentProfile) (Probe, error) {
	return Probe{}, errors.New("当前平台尚未接入窗口排列")
}

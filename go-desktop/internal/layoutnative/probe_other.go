//go:build !darwin

package layoutnative

import (
	"errors"

	"agentisland.local/core/agents"
	"agentisland.local/core/layout"
)

type Probe struct {
	Displays []layout.DisplayArea
	Windows  []layout.WindowCandidate
	Warnings []string
}

func Trusted() bool { return false }

func Enumerate(profiles []agents.AgentProfile) (Probe, error) {
	return Probe{}, errors.New("当前平台尚未接入窗口排列")
}

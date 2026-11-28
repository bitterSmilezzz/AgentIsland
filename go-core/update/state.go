package update

import (
	"errors"
	"strings"
	"sync"
)

type Phase string

const (
	PhaseIdle           Phase = "idle"
	PhaseChecking       Phase = "checking"
	PhaseAvailable      Phase = "available"
	PhaseInstalling     Phase = "installing"
	PhaseReadyToRestart Phase = "ready"
	PhaseSkipped        Phase = "skipped"
	PhaseFailed         Phase = "failed"
	PhaseRejected       Phase = "rejected"
)

// Status is one check result. Without an update the version fields stay empty:
// a fabricated version would be a claim the checker never made.
type Status struct {
	CurrentVersion string  `json:"currentVersion"`
	Available      bool    `json:"available"`
	Skipped        bool    `json:"skipped"`
	Version        *string `json:"version"`
	Notes          *string `json:"notes"`
	Date           *string `json:"date"`
}

type SessionStatus struct {
	Phase  string  `json:"phase"`
	Reason *string `json:"reason"`
}

type session struct {
	phase            Phase
	reason           *string
	currentVersion   *string
	availableVersion *string
}

// CommandState enforces the user-driven sequence at the command boundary,
// not only in the UI: commands are independently invocable.
type CommandState struct {
	mu      sync.Mutex
	session session
}

func isSignatureRefusal(reason string) bool {
	return strings.Contains(reason, "签名校验失败") && strings.Contains(reason, "拒绝安装")
}

func (c *CommandState) BeginCheck() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	// Rust derives Default on the phase, where Idle is the default variant;
	// the zero value of this string phase must behave the same way.
	if s.phase == "" {
		s.phase = PhaseIdle
	}
	switch s.phase {
	case PhaseIdle, PhaseAvailable, PhaseSkipped, PhaseFailed:
		s.phase = PhaseChecking
		s.reason = nil
		s.currentVersion = nil
		s.availableVersion = nil
		return nil
	case PhaseRejected:
		return errors.New("请先关闭签名校验拒绝说明")
	default:
		return errors.New("更新操作正在进行，或已有更新等待重启")
	}
}

func (c *CommandState) FinishCheck(status Status) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	if s.phase != PhaseChecking {
		return errors.New("更新检查状态已失效，请重新检查")
	}
	switch {
	case status.Available:
		s.phase = PhaseAvailable
	case status.Skipped:
		s.phase = PhaseSkipped
	default:
		s.phase = PhaseIdle
	}
	s.reason = nil
	current := status.CurrentVersion
	s.currentVersion = &current
	if status.Available && status.Version != nil {
		available := *status.Version
		s.availableVersion = &available
	} else {
		s.availableVersion = nil
	}
	return nil
}

func (c *CommandState) AbortCheck(reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	if s.phase != PhaseChecking {
		return
	}
	if isSignatureRefusal(reason) {
		s.phase = PhaseRejected
	} else {
		s.phase = PhaseFailed
	}
	s.reason = &reason
}

// SkipAvailableVersion persists only the version a check actually offered;
// the caller cannot supply one.
func (c *CommandState) SkipAvailableVersion(persist func(string) error) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	if s.phase != PhaseAvailable {
		return "", errors.New("请先检查并确认有可跳过的更新版本")
	}
	if s.currentVersion == nil {
		return "", errors.New("当前更新版本信息已失效，请重新检查")
	}
	if s.availableVersion == nil {
		return "", errors.New("当前更新版本信息已失效，请重新检查")
	}
	version := *s.availableVersion
	if !CanSkipVersion(version, *s.currentVersion) {
		return "", errors.New("只能跳过高于当前版本的更新")
	}
	if err := persist(version); err != nil {
		return "", err
	}
	s.phase = PhaseSkipped
	s.availableVersion = nil
	s.reason = nil
	return version, nil
}

func (c *CommandState) RestoreSkippedVersion(persist func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	if s.phase == PhaseChecking || s.phase == PhaseInstalling {
		return errors.New("当前更新操作完成后再恢复提示")
	}
	if err := persist(); err != nil {
		return err
	}
	if s.phase == PhaseSkipped {
		s.phase = PhaseIdle
		s.currentVersion = nil
		s.availableVersion = nil
		s.reason = nil
	}
	return nil
}

func (c *CommandState) BeginInstall() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	if s.phase != PhaseAvailable {
		return errors.New("请先检查更新并确认有可用版本")
	}
	s.phase = PhaseInstalling
	s.reason = nil
	return nil
}

func (c *CommandState) FinishInstall(result error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	if s.phase != PhaseInstalling {
		return errors.New("更新安装状态已失效，请重新检查")
	}
	if result == nil {
		s.phase = PhaseReadyToRestart
		s.reason = nil
		return nil
	}
	if isSignatureRefusal(result.Error()) {
		s.phase = PhaseRejected
	} else {
		s.phase = PhaseFailed
	}
	reason := result.Error()
	s.reason = &reason
	return nil
}

func (c *CommandState) TakeRestart() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	if s.phase != PhaseReadyToRestart {
		return false
	}
	s.phase = PhaseIdle
	s.reason = nil
	return true
}

// SessionStatus mirrors the Rust mapping exactly, including the part that looks
// like a bug: an Available phase reports "idle", because availability travels in
// the check result, not in the session phase.
func (c *CommandState) SessionStatus() (SessionStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	phase := "idle"
	switch s.phase {
	case PhaseChecking:
		phase = "checking"
	case PhaseInstalling:
		phase = "downloading"
	case PhaseReadyToRestart:
		phase = "ready"
	case PhaseSkipped:
		phase = "skipped"
	case PhaseFailed:
		phase = "failed"
	case PhaseRejected:
		phase = "rejected"
	}
	return SessionStatus{Phase: phase, Reason: s.reason}, nil
}

func (c *CommandState) DismissRejection() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.session
	if s.phase != PhaseRejected {
		return errors.New("当前没有待关闭的签名拒绝说明")
	}
	s.phase = PhaseIdle
	s.reason = nil
	return nil
}

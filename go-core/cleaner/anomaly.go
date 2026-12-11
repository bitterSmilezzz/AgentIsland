package cleaner

import (
	"strings"

	"agentisland.local/core/agents"
)

// TASK/SUP-01: the anomaly a `check` scan reports, and the rule that decides
// whether a running process is one. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/cleaner.rs (Anomaly /
// AnomalyType / classify_process in cli.rs).
//
// Two things this file deliberately does not do:
//
//   - it never decides on RSS size alone. The archive's classifier answers
//     "RSS alone is neither a fault nor authorization to terminate", so
//     AnomalyOverweight exists for the label set but no rule produces it;
//   - it never kills anything. Classify returns a description, and the
//     caller that wants to act has to run its own re-check.

// AnomalyType is what kind of thing was seen. The three names come from the
// archive; only two are producible today, and that is stated here rather than
// discovered later.
type AnomalyType string

const (
	// AnomalyOrphan is a process whose parent became launchd and which has no
	// evidence of recent activity.
	AnomalyOrphan AnomalyType = "orphan"
	// AnomalyHung is a process that stayed above its CPU floor for long enough
	// that the verdict is a measurement rather than a spike.
	AnomalyHung AnomalyType = "hung"
	// AnomalyOverweight is declared for the label set only. No classifier rule
	// produces it: RSS size is not a fault on its own.
	AnomalyOverweight AnomalyType = "overweight"
)

// Label is the one phrase an operator reads.
func (t AnomalyType) Label() string {
	switch t {
	case AnomalyOrphan:
		return "孤儿进程"
	case AnomalyHung:
		return "持续高负载"
	case AnomalyOverweight:
		return "内存超限"
	}
	return string(t)
}

// Anomaly is one candidate for cleanup. CommandPath is the executable identity
// recorded AT SCAN TIME: it is the caller's proof of "who we think we are
// about to touch", and the re-check compares it with a fresh process table.
// An empty CommandPath is not a wildcard -- the archive's plan refuses to act
// on one, and so does Plan.
type Anomaly struct {
	PID         int
	PPID        int
	ProfileID   string
	AgentName   string
	CommandPath string
	MemoryBytes uint64
	Type        AnomalyType
	Reason      string
}

// BatchCleanable reports whether this anomaly may go into a batch run. An
// orphan never does: killing a parentless process because a filter matched is
// how a user's own terminal session dies. The archive's rule is the same.
func (a Anomaly) BatchCleanable() bool { return a.Type != AnomalyOrphan }

// ClassifyInput is everything the rule is allowed to look at. Fields are passed
// in rather than read: this function must stay testable without a process table.
type ClassifyInput struct {
	PID  int
	PPID int
	// Name and Path are the process identity as observed.
	Name string
	Path string
	// CPUPercent is nil when this build could not measure it. nil is "unknown",
	// never zero: a process that was not measured must not look idle.
	CPUPercent  *float64
	MemoryBytes uint64
	// Hung is the three-state verdict from the health engine: nil means the
	// observation window is not old enough yet, which is "not measured".
	Hung *bool
	// RecentlyActive is whether this profile showed session activity inside the
	// orphan evidence window.
	RecentlyActive bool
}

// Classify decides whether one process is an anomaly. It returns false for
// processes it must never consider: pid <= MinTargetPID (launchd and the
// kernel), zombies, and anything under a standard application bundle.
func Classify(profile agents.AgentProfile, in ClassifyInput) (Anomaly, bool) {
	if in.PID <= MinTargetPID {
		return Anomaly{}, false
	}
	if !ProfileMatchesArgv(profile, in.Name, in.Path, nil) {
		return Anomaly{}, false
	}
	if isStandardAppBundle(in.Path) {
		return Anomaly{}, false
	}
	make := func(kind AnomalyType, reason string) Anomaly {
		return Anomaly{
			PID: in.PID, PPID: in.PPID, ProfileID: profile.ID, AgentName: profile.Name,
			CommandPath: in.Path, MemoryBytes: in.MemoryBytes, Type: kind, Reason: reason,
		}
	}
	// A hung verdict only counts when the engine says yes AND the CPU reading
	// is above the profile's own floor. The engine's "yes" already means
	// "continuous", so this is the second half of the archive's rule, not a
	// duplicate of it.
	if in.Hung != nil && *in.Hung && in.CPUPercent != nil {
		// No floor declared means no basis for the comparison. Guessing one would
		// invent a threshold, which is exactly the failure this repo keeps
		// recording, so an undeclared floor never produces a verdict.
		if floor := profile.CPUFloor; floor != nil && *in.CPUPercent > *floor {
			return make(AnomalyHung, "持续过载超阈值（单进程 CPU 高于该档案下限）"), true
		}
	}
	// An orphan is a process that lost its parent to launchd AND has no
	// recent session activity. The second half is what keeps a legitimately
	// detached-but-working agent out of the list.
	if in.PPID == 1 && !in.RecentlyActive && len(profile.ProcessNames) > 0 {
		return make(AnomalyOrphan, "主控终端已关闭，已脱离原会话成为孤儿进程（PPID=1）"), true
	}
	return Anomaly{}, false
}

// isStandardAppBundle reports whether path is the main executable of a normal
// macOS application bundle. Such a process is somebody's app, not a stray copy
// of an agent: the archive refuses to classify one, and so does this rule.
//
// The test is deliberately a substring and not a path parse: a bundle's inner
// layout is Apple's, and a parse would also have to decide what to do with a
// path that merely happens to contain the substring. The archive made the same
// choice, and matching its behaviour is the point of a port.
func isStandardAppBundle(path string) bool {
	return strings.Contains(path, ".app/Contents/MacOS")
}

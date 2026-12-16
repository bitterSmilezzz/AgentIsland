// Package taskexec is the contract layer for the general-purpose process
// executor of scheduled tasks (待决项对照第四节，方案 B).
//
// The user authorized the generic process executor on 2026-12-16: a task's
// configuration carries one command plus a timeout and an output cap; the
// executor runs it, classifies by exit, stops politely first, and records the
// result. This equal local arbitrary-code execution, so the contract requires:
// explicit opt-in (a task without a command never runs), an audit record for
// each attempt, a default-closed switch, and timeout/output limits.
//
// This package only holds pure judgements: command validation, output cap,
// exit classification, and the audit record shape. The actual process launch
// lives in taskexec/process.go.
package taskexec

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// Limits are the per-command guardrails. Zero means "use the default".
type Limits struct {
	TimeoutMS      int64
	OutputCapBytes int
	GraceMS        int64
}

const (
	DefaultTimeoutMS      int64 = 60_000
	MinTimeoutMS          int64 = 100
	MaxTimeoutMS          int64 = 24 * 60 * 60 * 1000
	DefaultOutputCapBytes int   = 16 * 1024
	MaxOutputCapBytes     int   = 1024 * 1024
	// CommandLimit is the longest accepted command line.
	CommandLimit = 4096
	// DefaultGraceMS is how long a timed-out process gets between SIGTERM and SIGKILL.
	DefaultGraceMS int64 = 5_000
	// MaxGraceMS caps the grace period.
	MaxGraceMS int64 = 5 * 60 * 1000
)

// Command is the parsed configuration of what a scheduled task runs.
type Command struct {
	Argv           []string
	TimeoutMS      int64
	OutputCapBytes int
	GraceMS        int64
}

// CommandRefusal is a fixed refusal code (empty means accepted).
type CommandRefusal string

const (
	RefusalEmptyCommand  CommandRefusal = "command_empty"
	RefusalTooLong       CommandRefusal = "command_too_long"
	RefusalUnsafeTimeout CommandRefusal = "timeout_out_of_range"
	RefusalUnsafeOutput  CommandRefusal = "output_cap_out_of_range"
	RefusalNullByte      CommandRefusal = "command_contains_nul"
)

// ParseCommand validates a configured command line (argv, no shell). It does
// NOT run a shell: the argv is executed directly, so shell metacharacters are
// literal arguments and cannot inject a second command.
func ParseCommand(argv []string, limits Limits) (Command, CommandRefusal) {
	if len(argv) == 0 {
		return Command{}, RefusalEmptyCommand
	}
	if strings.TrimSpace(argv[0]) == "" {
		return Command{}, RefusalEmptyCommand
	}
	total := 0
	for _, a := range argv {
		total += len(a) + 1
		if strings.IndexByte(a, 0) >= 0 {
			return Command{}, RefusalNullByte
		}
	}
	if total > CommandLimit {
		return Command{}, RefusalTooLong
	}
	timeout := limits.TimeoutMS
	if timeout == 0 {
		timeout = DefaultTimeoutMS
	}
	if timeout < MinTimeoutMS || timeout > MaxTimeoutMS {
		return Command{}, RefusalUnsafeTimeout
	}
	outputCap := limits.OutputCapBytes
	if outputCap == 0 {
		outputCap = DefaultOutputCapBytes
	}
	if outputCap < 0 || outputCap > MaxOutputCapBytes {
		return Command{}, RefusalUnsafeOutput
	}
	grace := limits.GraceMS
	if grace == 0 {
		grace = DefaultGraceMS
	}
	if grace < 0 || grace > MaxGraceMS {
		return Command{}, RefusalUnsafeTimeout
	}
	copied := append([]string(nil), argv...)
	return Command{Argv: copied, TimeoutMS: timeout, OutputCapBytes: outputCap, GraceMS: grace}, ""
}

// Outcome is one attempt's classified result.
type Outcome string

const (
	OutcomeSucceeded     Outcome = "succeeded"
	OutcomeFailed        Outcome = "failed"
	OutcomeTimedOut      Outcome = "timed_out"
	OutcomeStartFailed   Outcome = "start_failed"
	OutcomeNotConfigured Outcome = "not_configured"
)

// ClassifyOutcome maps a process result to an Outcome. startErr means the
// process could not be started at all; timedOut means the timeout fired and the
// process was killed; exitCode is used otherwise (0 = success).
//
// A time-out is a Failed for retry accounting (it really ran and was cut
// short), but it is reported as its own Outcome so a reader can tell it apart
// from a non-zero exit.
func ClassifyOutcome(startErr error, timedOut bool, exitCode int) Outcome {
	if startErr != nil {
		return OutcomeStartFailed
	}
	if timedOut {
		return OutcomeTimedOut
	}
	if exitCode == 0 {
		return OutcomeSucceeded
	}
	return OutcomeFailed
}

// Failed reports whether the outcome should count as a failure for retry
// accounting. TimedOut ran and was cut short, so it fails; StartFailed never
// started — it is not the task's fault but it is still not success. Only
// NotConfigured is neither success nor failure (it is abandoned).
func (o Outcome) Failed() bool {
	switch o {
	case OutcomeFailed, OutcomeTimedOut, OutcomeStartFailed:
		return true
	}
	return false
}

// TruncateOutput caps captured output to the byte limit without splitting a
// UTF-8 rune. It returns the kept text (bounded) and whether it was cut.
// The cap is a hard limit: kept bytes never exceed cap.
func TruncateOutput(raw []byte, cap int) (string, bool) {
	if cap < 0 {
		cap = 0
	}
	if len(raw) <= cap {
		return string(raw), false
	}
	cut := raw[:cap]
	// Walk back to a rune boundary.
	for len(cut) > 0 && !utf8.Valid(cut) {
		_, size := utf8.DecodeLastRune(cut)
		if size == 0 || size == 1 {
			cut = cut[:len(cut)-1]
			continue
		}
		cut = cut[:len(cut)-size]
	}
	return string(cut), true
}

// ErrNoCommand is returned by a configured executor when the task has no
// command configured: a task without a command never runs.
var ErrNoCommand = errors.New("task has no command configured")

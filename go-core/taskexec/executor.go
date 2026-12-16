package taskexec

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"agentisland.local/core/internal/schedule"
)

// AuditRecord is one line of the per-attempt audit log.
type AuditRecord struct {
	At         string   `json:"at"`
	TaskID     string   `json:"task_id"`
	Outcome    string   `json:"outcome"`
	ExitCode   int      `json:"exit_code"`
	TimedOut   bool     `json:"timed_out"`
	StartErr   string   `json:"start_error,omitempty"`
	DurationMS int64    `json:"duration_ms"`
	Truncated  bool     `json:"truncated"`
	Output     string   `json:"output"`
	Command    []string `json:"command"`
}

// Executor is the general-purpose process executor for scheduled tasks (方案 B).
// It implements schedule.Executor: Execute is called for a due task; the task's
// command comes from the explicit command table, and every attempt is written
// to the audit log.
//
// Default is closed: with no command entry the task reports NotConfigured (the
// scheduler abandons the attempt without retry). Only an explicit entry turns
// execution on.
type Executor struct {
	ConfigPath string
	AuditPath  string
	Ctx        context.Context

	mu sync.Mutex
}

// NewExecutor builds a process executor with an explicit command table and an
// audit log file path.
func NewExecutor(configPath, auditPath string) *Executor {
	return &Executor{ConfigPath: configPath, AuditPath: auditPath, Ctx: context.Background()}
}

// Enabled reports whether the command table exists (explicit opt-in).
func (e *Executor) Enabled() bool {
	_, err := os.Stat(e.ConfigPath)
	return err == nil
}

// Execute implements schedule.Executor.
func (e *Executor) Execute(taskID, spec string) schedule.Outcome {
	ctx := e.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	table, err := LoadConfig(e.ConfigPath)
	if err != nil {
		// A corrupt table must not run anything: report failure so the problem is
		// visible, not silently treated as "no command".
		e.writeAudit(AuditRecord{At: time.Now().UTC().Format(time.RFC3339Nano), TaskID: taskID, Outcome: string(OutcomeStartFailed), ExitCode: -1, StartErr: "config: " + err.Error()})
		return schedule.Failed
	}
	entry, ok := table[taskID]
	if !ok {
		return schedule.NotConfigured
	}
	cmd, refusal := ParseCommand(entry.Argv, Limits{TimeoutMS: entry.TimeoutMS, OutputCapBytes: entry.OutputCapBytes, GraceMS: entry.GraceMS})
	if refusal != "" {
		e.writeAudit(AuditRecord{At: time.Now().UTC().Format(time.RFC3339Nano), TaskID: taskID, Outcome: string(OutcomeStartFailed), ExitCode: -1, StartErr: "command: " + string(refusal)})
		return schedule.Failed
	}
	res := Run(ctx, cmd)
	e.writeAudit(AuditRecord{
		At: time.Now().UTC().Format(time.RFC3339Nano), TaskID: taskID, Outcome: string(res.Outcome),
		ExitCode: res.ExitCode, TimedOut: res.TimedOut, StartErr: res.StartErr, DurationMS: res.DurationMS,
		Truncated: res.Truncated, Output: res.Output, Command: res.Command,
	})
	if res.Outcome == OutcomeSucceeded {
		return schedule.Succeeded
	}
	return schedule.Failed
}

// writeAudit appends one JSON record line to the audit log. Errors are ignored:
// the audit is best-effort evidence, not a reason to change the outcome.
func (e *Executor) writeAudit(rec AuditRecord) {
	if e.AuditPath == "" {
		return
	}
	// Output could contain arbitrary bytes; JSON encoding already escapes them.
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	line = append(line, '\n')
	e.mu.Lock()
	defer e.mu.Unlock()
	_ = os.MkdirAll(filepath.Dir(e.AuditPath), 0o755)
	f, err := os.OpenFile(e.AuditPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

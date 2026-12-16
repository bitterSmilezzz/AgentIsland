package taskexec

import (
	"bytes"
	"context"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// Result is one attempt's full record (audit shape).
type Result struct {
	Outcome    Outcome
	ExitCode   int
	TimedOut   bool
	StartErr   string
	Output     string
	Truncated  bool
	DurationMS int64
	Command    []string
}

// boundedOutput collects at most cap bytes of stdout+stderr.
type boundedOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
	cap int
	cut bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.cap - b.buf.Len()
	if room <= 0 {
		b.cut = true
		return len(p), nil
	}
	if len(p) > room {
		b.buf.Write(p[:room])
		b.cut = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

// Run executes one command with a timeout, a grace period and an output cap.
// It never uses a shell: argv is executed directly.
//
// On timeout the process is stopped politely first: SIGTERM, wait GraceMS, then
// SIGKILL if it is still alive. The returned Result is the audit record.
func Run(ctx context.Context, cmd Command) Result {
	start := time.Now()
	r := Result{Command: append([]string(nil), cmd.Argv...)}
	out := &boundedOutput{cap: cmd.OutputCapBytes}
	c := exec.Command(cmd.Argv[0], cmd.Argv[1:]...)
	c.Stdout = out
	c.Stderr = out
	err := c.Start()
	if err != nil {
		r.Outcome = OutcomeStartFailed
		r.StartErr = err.Error()
		r.DurationMS = time.Since(start).Milliseconds()
		return r
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- c.Wait() }()
	timeout := time.Duration(cmd.TimeoutMS) * time.Millisecond
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var waitErr error
	timedOut := false
	select {
	case waitErr = <-waitCh:
	case <-timer.C:
		timedOut = true
		r.TimedOut = true
		// Polite first: SIGTERM, then grace, then SIGKILL.
		_ = c.Process.Signal(syscall.SIGTERM)
		grace := time.Duration(cmd.GraceMS) * time.Millisecond
		if grace <= 0 {
			grace = time.Duration(DefaultGraceMS) * time.Millisecond
		}
		gt := time.NewTimer(grace)
		select {
		case waitErr = <-waitCh:
			gt.Stop()
		case <-gt.C:
			_ = c.Process.Kill()
			waitErr = <-waitCh
		}
	case <-ctx.Done():
		// Caller cancellation is also a polite-first stop.
		r.TimedOut = true
		_ = c.Process.Signal(syscall.SIGTERM)
		grace := time.Duration(cmd.GraceMS) * time.Millisecond
		if grace <= 0 {
			grace = time.Duration(DefaultGraceMS) * time.Millisecond
		}
		gt := time.NewTimer(grace)
		select {
		case waitErr = <-waitCh:
			gt.Stop()
		case <-gt.C:
			_ = c.Process.Kill()
			waitErr = <-waitCh
		}
	}
	r.DurationMS = time.Since(start).Milliseconds()
	exitCode := -1
	if c.ProcessState != nil {
		exitCode = c.ProcessState.ExitCode()
	}
	r.ExitCode = exitCode
	if timedOut {
		r.Outcome = OutcomeTimedOut
	} else if waitErr != nil {
		r.Outcome = OutcomeFailed
	} else {
		r.Outcome = OutcomeSucceeded
	}
	// Bound the captured text as well (defence in depth: the writer already
	// capped at the byte level; this also guards a concurrent writer).
	raw := out.buf.Bytes()
	text, cut := TruncateOutput(raw, cmd.OutputCapBytes)
	r.Output = text
	r.Truncated = cut || out.cut
	return r
}

// Execute is the schedule.Executor-shaped entry. It returns the Outcome, and
// the caller (audit writer) gets the full Result from RunResult.
func Execute(ctx context.Context, cmd Command) Outcome {
	return Run(ctx, cmd).Outcome
}

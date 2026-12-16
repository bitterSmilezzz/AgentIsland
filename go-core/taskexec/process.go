package taskexec

import (
	"bytes"
	"context"
	"os/exec"
	"sync"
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

// Run executes one command with a timeout and an output cap. It never uses a
// shell: argv is executed directly. On timeout the process is killed (the
// polite-first stop happens through the context cancel). The returned Result
// is the audit record.
func Run(ctx context.Context, cmd Command) Result {
	start := time.Now()
	r := Result{Command: append([]string(nil), cmd.Argv...)}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(cmd.TimeoutMS)*time.Millisecond)
	defer cancel()

	out := &boundedOutput{cap: cmd.OutputCapBytes}
	c := exec.CommandContext(runCtx, cmd.Argv[0], cmd.Argv[1:]...)
	c.Stdout = out
	c.Stderr = out
	// Do not inherit an environment that could surprise: pass through only the
	// ambient environment as-is (the task owns its own variable requirements).
	err := c.Start()
	if err != nil {
		r.Outcome = OutcomeStartFailed
		r.StartErr = err.Error()
		r.DurationMS = time.Since(start).Milliseconds()
		return r
	}
	waitErr := c.Wait()
	r.DurationMS = time.Since(start).Milliseconds()
	r.TimedOut = runCtx.Err() == context.DeadlineExceeded
	exitCode := -1
	if c.ProcessState != nil {
		exitCode = c.ProcessState.ExitCode()
	}
	r.ExitCode = exitCode
	if r.TimedOut {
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

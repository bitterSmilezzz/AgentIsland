package managedrun

import "time"

// LaunchRefusalKind is which of the three stages refused.
type LaunchRefusalKind string

const (
	LaunchNotAuthorized LaunchRefusalKind = "not_authorized"
	LaunchHandshake     LaunchRefusalKind = "handshake"
	LaunchSpawn         LaunchRefusalKind = "spawn"
)

// LaunchRefusal is why a run never started. Three classes are kept apart
// because the caller's next action differs for each: an authorization problem
// is answered by the user, a handshake problem by looking at the runner, and a
// spawn problem by looking at the environment.
type LaunchRefusal struct {
	Kind LaunchRefusalKind
	// Detail names the specific refusal inside its class.
	Detail string
}

func (r LaunchRefusal) Error() string {
	if r.Detail == "" {
		return string(r.Kind)
	}
	return string(r.Kind) + ": " + r.Detail
}

// RefusedBeforeSpawn reports whether the refusal happened before any process
// existed. Only an authorization refusal guarantees that.
func (r LaunchRefusal) RefusedBeforeSpawn() bool {
	return r.Kind == LaunchNotAuthorized
}

// RunnerLauncher starts one runner process and talks to it. It is an
// interface rather than a concrete process so the ordering rules below can be
// pinned without spawning anything -- the whole point of this layer is the
// order, and a test that starts a real process cannot assert that
// authorization happened *before* the spawn.
//
// The ticket lives with the launcher because the secret has to be the same
// value that is delivered and the same value that is verified; splitting it
// across two callers would let one deliver what another checks.
type RunnerLauncher interface {
	// Start begins the process. It must not verify identity -- that is the
	// handshake's job, and doing it here would hide the ordering.
	Start() error
	// Ticket returns this launch's ticket and the secret to hand the child.
	Ticket() (*HandshakeTicket, string, error)
	// DeliverSecret hands the one-time secret over standard input. Not an
	// environment variable: a child can pass those on.
	DeliverSecret(secret string) error
	// ReadEcho waits for the child to echo the secret back, bounded by the
	// caller's timeout.
	ReadEcho(timeout time.Duration) (string, error)
	// TryWait reports whether the process has finished, without blocking.
	// done is false while it still runs; a nil code with done true means the
	// process died from a signal. This is how the supervisor notices a runner
	// that died without writing a report.
	TryWait() (code *int, done bool, err error)
	// ReadLine reads one line the runner wrote to its own standard output
	// after the handshake, bounded by timeout.
	ReadLine(timeout time.Duration) (string, error)
	// PID is the pid this build recorded when it started the process.
	PID() uint32
	// Stop reclaims the process. Called on every failure after Start.
	Stop() error
}

// RunSession is one started and verified run.
type RunSession struct {
	Authorization RunAuthorization
	Runner        VerifiedRunner
	// History is nil when capture is off -- the run proceeds without it, and
	// writing history is a separate consent rather than a precondition.
	History  *HistoryWriteGrant
	Launcher RunnerLauncher
}

// PID is the process this session verified. Zero means the session has no
// launcher, which only happens for a zero value.
func (s RunSession) PID() uint32 {
	if s.Launcher == nil {
		return 0
	}
	return s.Launcher.PID()
}

// Abort stops the run, so a caller never has to reach into the launcher.
func (s RunSession) Abort() error {
	if s.Launcher == nil {
		return nil
	}
	return s.Launcher.Stop()
}

// LaunchRun performs one "Run now" in the only order that is safe:
// authorize, then spawn, then handshake, then history grant.
//
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_launch.rs,
// which defines this order rather than leaving it open. Three rules, each a
// security property rather than a style:
//
//  1. **Authorize before spawning.** The other order (spawn, then judge) gives
//     an unauthorized project a running process, and no later check takes it
//     back. The provisional runner is authorized first; the real runner only
//     exists after the handshake, but both must be the same id and generation,
//     which makes the provisional check sound.
//  2. **A failed handshake must reclaim the process.** The handshake is how this
//     build knows the process is the one it started. Not knowing that and
//     letting it run turns "verification failed" into "still running".
//  3. **History credentials are sent only when capture is on.** Not getting
//     them does not stop the run; it only means history cannot be written.
//
// What the process actually does is the caller's business and is not decided
// here: this layer only fixes how safely to get it started and verified.
func LaunchRun(
	project *ProjectAuthorization,
	target RunTarget,
	role RunRole,
	claimVersion uint64,
	runnerID string,
	generation uint64,
	echoTimeout time.Duration,
	launcher RunnerLauncher,
) (RunSession, *LaunchRefusal) {
	// Step 1: authorization, before anything is started.
	provisional, err := NewVerifiedRunner(runnerID, generation)
	if err != nil {
		return RunSession{}, &LaunchRefusal{Kind: LaunchNotAuthorized, Detail: err.Error()}
	}
	authorization, err := project.AuthorizeRun(target, role, provisional, claimVersion)
	if err != nil {
		return RunSession{}, &LaunchRefusal{Kind: LaunchNotAuthorized, Detail: err.Error()}
	}

	// Step 2: spawn.
	if err := launcher.Start(); err != nil {
		return RunSession{}, &LaunchRefusal{Kind: LaunchSpawn, Detail: err.Error()}
	}
	ticket, secret, err := launcher.Ticket()
	if err != nil {
		_ = launcher.Stop()
		return RunSession{}, &LaunchRefusal{Kind: LaunchSpawn, Detail: err.Error()}
	}
	if err := launcher.DeliverSecret(secret); err != nil {
		// The process exists, so it has to be reclaimed before returning.
		_ = launcher.Stop()
		return RunSession{}, &LaunchRefusal{Kind: LaunchSpawn, Detail: err.Error()}
	}

	// Step 3: handshake. Every failure here reclaims the process.
	echoed, err := launcher.ReadEcho(echoTimeout)
	if err != nil {
		_ = launcher.Stop()
		return RunSession{}, &LaunchRefusal{Kind: LaunchHandshake, Detail: err.Error()}
	}
	if err := ticket.Claim(echoed, launcher.PID()); err != nil {
		_ = launcher.Stop()
		return RunSession{}, &LaunchRefusal{Kind: LaunchHandshake, Detail: err.Error()}
	}
	runner, err := NewVerifiedRunner(runnerID, generation)
	if err != nil {
		_ = launcher.Stop()
		return RunSession{}, &LaunchRefusal{Kind: LaunchHandshake, Detail: err.Error()}
	}

	// Step 4: history credentials, when capture is on.
	var history *HistoryWriteGrant
	if grant, err := authorization.GrantHistoryWrite(project, target, runner, claimVersion); err == nil {
		history = &grant
	}

	return RunSession{Authorization: authorization, Runner: runner, History: history, Launcher: launcher}, nil
}

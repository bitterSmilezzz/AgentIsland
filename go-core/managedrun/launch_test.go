package managedrun

import (
	"errors"
	"testing"
	"time"
)

// fakeLauncher records the order of calls so the ordering rules can be
// asserted. A real process cannot answer "was Start called before the
// authorization check" -- that is the whole reason this layer takes an
// interface.
type fakeLauncher struct {
	starts, stops, tickets, secrets, echoes int
	waits, reads                            int
	startErr, ticketErr, deliverErr         error
	echoErr                                 error
	lineErr, waitErr                        error
	ticket                                  *HandshakeTicket
	secret                                  string
	lines                                   []string
	pid                                     uint32
	waitCode                                *int
	waitDone                                bool
}

func (f *fakeLauncher) Start() error { f.starts++; return f.startErr }

func (f *fakeLauncher) Ticket() (*HandshakeTicket, string, error) {
	f.tickets++
	if f.ticketErr != nil {
		return nil, "", f.ticketErr
	}
	if f.ticket == nil {
		ticket, secret, err := IssueTicket("runner-a", 1, f.pid)
		if err != nil {
			return nil, "", err
		}
		f.ticket, f.secret = ticket, secret
	}
	return f.ticket, f.secret, nil
}

func (f *fakeLauncher) DeliverSecret(secret string) error { f.secrets++; return f.deliverErr }

func (f *fakeLauncher) ReadEcho(timeout time.Duration) (string, error) {
	f.echoes++
	if f.echoErr != nil {
		return "", f.echoErr
	}
	return f.secret, nil
}

func (f *fakeLauncher) PID() uint32 { return f.pid }
func (f *fakeLauncher) Stop() error { f.stops++; return nil }

func (f *fakeLauncher) TryWait() (*int, bool, error) {
	f.waits++
	if f.waitErr != nil {
		return nil, false, f.waitErr
	}
	return f.waitCode, f.waitDone, nil
}

func (f *fakeLauncher) ReadLine(timeout time.Duration) (string, error) {
	f.reads++
	if f.lineErr != nil {
		return "", f.lineErr
	}
	if len(f.lines) == 0 {
		return "", errors.New("fixture: no line queued")
	}
	line := f.lines[0]
	f.lines = f.lines[1:]
	return line, nil
}

const (
	fixtureProject = "11111111-1111-4111-8111-111111111111"
	fixtureTask    = "22222222-2222-4222-8222-222222222222"
	fixtureRun     = "33333333-3333-4333-8333-333333333333"
)

func launchFixture(t *testing.T) (*ProjectAuthorization, RunTarget) {
	t.Helper()
	project, err := NewProjectAuthorization(fixtureProject)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	target, err := NewRunTarget(fixtureProject, fixtureTask, fixtureRun)
	if err != nil {
		t.Fatal(err)
	}
	// Authorization also requires the runner to be on this project's list; a
	// fixture that skipped this would pass for the wrong reason.
	runner, err := NewVerifiedRunner("runner-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := project.GrantRunner(RunRoleExecutor, runner); err != nil {
		t.Fatal(err)
	}
	return project, target
}

// The first rule, and the one that matters most: an unauthorized project must
// not get a process at all. Start() has to have been called zero times.
func TestLaunchRunAuthorizesBeforeSpawning(t *testing.T) {
	project, target := launchFixture(t)
	if err := project.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	launcher := &fakeLauncher{pid: 42}
	_, refusal := LaunchRun(project, target, RunRoleExecutor, 1, "runner-a", 1, time.Second, launcher)
	if refusal == nil || refusal.Kind != LaunchNotAuthorized {
		t.Fatalf("an unauthorized project must be refused, got %v", refusal)
	}
	if launcher.starts != 0 || launcher.stops != 0 {
		t.Fatalf("a refused launch must not touch any process: starts=%d stops=%d", launcher.starts, launcher.stops)
	}
	if !refusal.RefusedBeforeSpawn() {
		t.Fatal("an authorization refusal happens before any process exists")
	}
}

// The second rule: a failed handshake must reclaim the process.
func TestLaunchRunReclaimsTheProcessWhenTheHandshakeFails(t *testing.T) {
	project, target := launchFixture(t)
	launcher := &fakeLauncher{pid: 42, echoErr: errors.New("echo timed out")}
	_, refusal := LaunchRun(project, target, RunRoleExecutor, 1, "runner-a", 1, time.Second, launcher)
	if refusal == nil || refusal.Kind != LaunchHandshake {
		t.Fatalf("a failed handshake must be reported as such, got %v", refusal)
	}
	if launcher.starts != 1 || launcher.stops != 1 {
		t.Fatalf("the process started and must be reclaimed: starts=%d stops=%d", launcher.starts, launcher.stops)
	}
	if refusal.RefusedBeforeSpawn() {
		t.Fatal("a handshake refusal happens after the process exists")
	}
}

// A wrong echo is a handshake failure too, and equally has to reclaim the
// process: the ticket names one pid and the launcher reports another.
func TestLaunchRunReclaimsTheProcessWhenTheEchoComesFromAnotherProcess(t *testing.T) {
	project, target := launchFixture(t)
	ticket, secret, err := IssueTicket("runner-a", 1, 42)
	if err != nil {
		t.Fatal(err)
	}
	// Echo the right secret from pid 43: the secret matches, the process does not.
	launcher := &fakeLauncher{pid: 43, ticket: ticket, secret: secret}
	_, refusal := LaunchRun(project, target, RunRoleExecutor, 1, "runner-a", 1, time.Second, launcher)
	if refusal == nil || refusal.Kind != LaunchHandshake {
		t.Fatalf("a process that is not the one we started must be refused, got %v", refusal)
	}
	if launcher.stops != 1 {
		t.Fatalf("the process must be reclaimed, stops=%d", launcher.stops)
	}
}

// Delivery failure happens after Start, so the process exists and must be
// reclaimed -- the easiest branch to get wrong.
func TestLaunchRunReclaimsTheProcessWhenTheSecretCannotBeDelivered(t *testing.T) {
	project, target := launchFixture(t)
	launcher := &fakeLauncher{pid: 42, deliverErr: errors.New("stdin closed")}
	_, refusal := LaunchRun(project, target, RunRoleExecutor, 1, "runner-a", 1, time.Second, launcher)
	if refusal == nil || refusal.Kind != LaunchSpawn {
		t.Fatalf("a delivery failure is a spawn-class refusal, got %v", refusal)
	}
	if launcher.starts != 1 || launcher.stops != 1 {
		t.Fatalf("the started process must be reclaimed: starts=%d stops=%d", launcher.starts, launcher.stops)
	}
}

// A spawn that never happened has nothing to reclaim.
func TestLaunchRunStopsNothingWhenTheSpawnFails(t *testing.T) {
	project, target := launchFixture(t)
	launcher := &fakeLauncher{pid: 42, startErr: errors.New("cannot start")}
	_, refusal := LaunchRun(project, target, RunRoleExecutor, 1, "runner-a", 1, time.Second, launcher)
	if refusal == nil || refusal.Kind != LaunchSpawn {
		t.Fatalf("a failed spawn must be reported as such, got %v", refusal)
	}
	if launcher.stops != 0 {
		t.Fatalf("nothing was started, so nothing may be stopped: stops=%d", launcher.stops)
	}
}

// The happy path: the session carries the verified runner, and with capture off
// it carries no history grant -- and that does not block the run.
func TestLaunchRunSucceedsWithoutAHistoryGrant(t *testing.T) {
	project, target := launchFixture(t)
	if err := project.SetHistoryCaptureEnabled(false); err != nil {
		t.Fatal(err)
	}
	launcher := &fakeLauncher{pid: 42}
	session, refusal := LaunchRun(project, target, RunRoleExecutor, 1, "runner-a", 1, time.Second, launcher)
	if refusal != nil {
		t.Fatalf("a valid launch must succeed: %v", refusal)
	}
	if session.History != nil {
		t.Fatal("history credentials must not be granted while capture is off")
	}
	if session.Runner.ID() != "runner-a" || session.Runner.Generation() != 1 {
		t.Fatalf("the verified runner is the one that answered: %+v", session.Runner)
	}
	if launcher.stops != 0 {
		t.Fatal("a successful launch must leave the process running")
	}
}

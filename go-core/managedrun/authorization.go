package managedrun

import "strings"

// Managed-run authorisation predicates. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_authorization.rs,
// pure judgement: no IO, no process, no persistence.
//
// The shape of the problem: permission is granted once and then checked many
// times, over a stretch of time in which the user may change their mind. A run
// authorisation is a snapshot, and every privileged action has to revalidate it
// against the *current* policy. Three separate questions:
//
//  1. May this project run anything at all? A new project begins closed.
//  2. In which role, and by which runner? A project id or a caller-supplied
//     runner name proves neither.
//  3. May this run store history? That is its own opt-in with its own version,
//     because "permission to run" and "permission to keep a record" are
//     different consents and users revoke them separately.
//
// The two versions are counters that step on every scope change. A snapshot
// carries the numbers it was issued under, so a later change makes it
// detectably stale rather than silently still valid.

// RunRole is a project capability. Planning, execution and review are separate
// roles: a planner does not execute merely because it holds a run.
type RunRole string

const (
	RunRolePlanner  RunRole = "planner"
	RunRoleExecutor RunRole = "executor"
	RunRoleReviewer RunRole = "reviewer"
)

// RunAction is an action checked against a run grant.
//
// External effects — pushing to a Git remote, publishing a release, sending a
// notification — are deliberately absent. Each needs its own subsystem
// authorisation; a run grant must not become a general-purpose permit.
type RunAction string

const (
	RunActionPlan         RunAction = "plan"
	RunActionExecute      RunAction = "execute"
	RunActionReview       RunAction = "review"
	RunActionStoreHistory RunAction = "store_history"
)

// RunRefusal is the fixed refusal code. Each value is distinct because the
// caller's next step differs: ask the user, refresh the snapshot, or stop.
type RunRefusal string

const (
	RefusalInvalidIdentity      RunRefusal = "invalid_identity"
	RefusalProjectNotAuthorized RunRefusal = "project_not_authorized"
	RefusalRunnerNotAuthorized  RunRefusal = "runner_not_authorized"
	RefusalTargetMismatch       RunRefusal = "run_target_mismatch"
	RefusalAuthorizationChanged RunRefusal = "authorization_changed"
	RefusalHistoryPolicyChanged RunRefusal = "history_policy_changed"
	RefusalStaleRunnerIdentity  RunRefusal = "stale_runner_identity"
	RefusalStaleExecutionClaim  RunRefusal = "stale_execution_claim"
	RefusalActionNotAuthorized  RunRefusal = "action_not_authorized"
	RefusalRunVersionExhausted  RunRefusal = "version_exhausted"
)

func (r RunRefusal) Error() string { return string(r) }

const (
	maxRunIdentifierLength = 128
	maxRunVersion          = ^uint64(0)
)

// validRunID accepts only opaque identifiers: not paths, not user-visible
// titles, not remote identities. The byte set is deliberately narrow so an id
// cannot smuggle a path separator or a traversal sequence into a key.
func validRunID(value string) bool {
	if value == "" || len(value) > maxRunIdentifierLength {
		return false
	}
	for _, c := range value {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	// A dot is allowed because versions and tags use it, but a run of dots is a
	// traversal spelled with permitted characters: "project..1" is a path
	// fragment wearing an identifier's clothes.
	return !strings.Contains(value, "..")
}

func nextRunVersion(current uint64) (uint64, error) {
	if current >= maxRunVersion {
		return 0, RefusalRunVersionExhausted
	}
	return current + 1, nil
}

// RunTarget is the immutable (project, task, run) tuple.
//
// The run id is the key for leases, history and recovery. Using the runner id
// as the key would make two runs on one runner evict each other during recovery.
type RunTarget struct {
	ProjectID string
	TaskID    string
	RunID     string
}

// NewRunTarget validates the three opaque identifiers.
func NewRunTarget(projectID, taskID, runID string) (RunTarget, error) {
	if !validRunID(projectID) || !validRunID(taskID) || !validRunID(runID) {
		return RunTarget{}, RefusalInvalidIdentity
	}
	return RunTarget{ProjectID: projectID, TaskID: taskID, RunID: runID}, nil
}

// equal reports whether both tuples are the same tuple. Comparison is
// field-by-field on purpose: a struct-wide == would start silently accepting
// any field added later.
func (t RunTarget) equal(other RunTarget) bool {
	return t.ProjectID == other.ProjectID && t.TaskID == other.TaskID && t.RunID == other.RunID
}

// VerifiedRunner is proof-like identity produced by the trusted local launcher.
// It holds no reusable credential and carries no re-authentication material.
//
// The generation fences a restarted process even when it reuses the same stable
// runner id: a snapshot issued to generation 1 must not be honoured by 2.
type VerifiedRunner struct {
	id         string
	generation uint64
}

// NewVerifiedRunner must be called only after the local launcher has
// authenticated the exact process or session.
//
// There is no production caller. Nothing here turns a user-typed name into a
// verified identity: a project id, a task id and an agent's display name all
// fail the only test that matters, which is that the launcher saw the process.
// It is exported because the handshake and the fixtures need the same door, and
// a second unexported copy of the same check would be the thing that drifts.
func NewVerifiedRunner(id string, generation uint64) (VerifiedRunner, error) {
	if !validRunID(id) || generation == 0 {
		return VerifiedRunner{}, RefusalInvalidIdentity
	}
	return VerifiedRunner{id: id, generation: generation}, nil
}

// ID is the runner's stable identifier.
func (r VerifiedRunner) ID() string { return r.id }

// Generation changes on every restart of the same runner id.
func (r VerifiedRunner) Generation() uint64 { return r.generation }

// ProjectAuthorization is the current local policy for one project.
//
// It starts closed: a project never granted anything runs nothing and collects
// no history. Changing scope steps the relevant version, which is what makes a
// snapshot issued before the change detectably stale.
type ProjectAuthorization struct {
	projectID            string
	enabled              bool
	authorizationVersion uint64
	historyCapture       bool
	historyPolicyVersion uint64
	runners              map[RunRole][]string
}

// NewProjectAuthorization starts closed, with both versions at 1.
//
// The versions start at 1 rather than 0 because 0 is reserved for "no claim
// version was presented" — a caller that forgot to pass one must be refused,
// not silently treated as the first generation.
func NewProjectAuthorization(projectID string) (*ProjectAuthorization, error) {
	if !validRunID(projectID) {
		return nil, RefusalInvalidIdentity
	}
	return &ProjectAuthorization{
		projectID:            projectID,
		authorizationVersion: 1,
		historyPolicyVersion: 1,
		runners:              map[RunRole][]string{},
	}, nil
}

// ProjectID is the project this policy belongs to.
func (p *ProjectAuthorization) ProjectID() string { return p.projectID }

// Enabled reports whether the project may run at all.
func (p *ProjectAuthorization) Enabled() bool { return p.enabled }

// HistoryCaptureEnabled reports whether storing history is opted in.
func (p *ProjectAuthorization) HistoryCaptureEnabled() bool { return p.historyCapture }

// AuthorizationVersion is the counter a run snapshot must carry.
func (p *ProjectAuthorization) AuthorizationVersion() uint64 { return p.authorizationVersion }

// HistoryPolicyVersion is the separate history opt-in counter.
func (p *ProjectAuthorization) HistoryPolicyVersion() uint64 { return p.historyPolicyVersion }

// HoldsRunner reports whether this role currently carries this runner.
//
// Exported because revalidation has to ask the same question the snapshot does,
// and it has to ask it of the current policy rather than of the snapshot.
func (p *ProjectAuthorization) HoldsRunner(role RunRole, runnerID string) bool {
	for _, id := range p.runners[role] {
		if id == runnerID {
			return true
		}
	}
	return false
}

// GrantRunner adds a runner identity for one role.
//
// Granting is idempotent: re-granting an already granted pair must not step a
// version, or every restart would invalidate live snapshots for a reason the
// user cannot see. A NEW grant does step it, so snapshots issued under the old
// scope become detectably stale instead of silently inheriting the wider scope.
func (p *ProjectAuthorization) GrantRunner(role RunRole, runner VerifiedRunner) error {
	if p.HoldsRunner(role, runner.ID()) {
		return nil
	}
	next, err := nextRunVersion(p.authorizationVersion)
	if err != nil {
		return err
	}
	p.runners[role] = append(p.runners[role], runner.ID())
	p.authorizationVersion = next
	return nil
}

// RevokeRunner removes a runner from one role.
//
// An unknown role or an unknown runner is a no-op: revoking what was never
// granted must not step a version, for the same reason granting twice does not.
func (p *ProjectAuthorization) RevokeRunner(role RunRole, runnerID string) error {
	if !p.HoldsRunner(role, runnerID) {
		return nil
	}
	next, err := nextRunVersion(p.authorizationVersion)
	if err != nil {
		return err
	}
	kept := make([]string, 0, len(p.runners[role]))
	for _, id := range p.runners[role] {
		if id != runnerID {
			kept = append(kept, id)
		}
	}
	p.runners[role] = kept
	p.authorizationVersion = next
	return nil
}

// SetEnabled opens or closes the project. A no-op change does not step a
// version, or a redundant click would invalidate every live run.
func (p *ProjectAuthorization) SetEnabled(enabled bool) error {
	if p.enabled == enabled {
		return nil
	}
	next, err := nextRunVersion(p.authorizationVersion)
	if err != nil {
		return err
	}
	p.enabled = enabled
	p.authorizationVersion = next
	return nil
}

// SetHistoryCaptureEnabled is the history opt-in.
//
// Enabling capture is possible only after the project itself is enabled: an
// opt-in that quietly arranges for collection to start later is worse than a
// refusal. The history version is independent of the authorisation version, so
// a stale snapshot reports "history policy changed" rather than the vague
// "authorisation changed" — which is what makes "the user turned capture off"
// distinguishable from "the user revoked permission" while troubleshooting.
func (p *ProjectAuthorization) SetHistoryCaptureEnabled(enabled bool) error {
	if enabled && !p.enabled {
		return RefusalProjectNotAuthorized
	}
	if p.historyCapture == enabled {
		return nil
	}
	next, err := nextRunVersion(p.historyPolicyVersion)
	if err != nil {
		return err
	}
	p.historyCapture = enabled
	p.historyPolicyVersion = next
	return nil
}

// AuthorizeRun issues a run snapshot, or a refusal.
//
// Order matters for diagnosis: the target is checked before the project, so a
// snapshot for the wrong project says so even when that project is closed.
func (p *ProjectAuthorization) AuthorizeRun(target RunTarget, role RunRole, runner VerifiedRunner, claimVersion uint64) (RunAuthorization, error) {
	if target.ProjectID != p.projectID {
		return RunAuthorization{}, RefusalTargetMismatch
	}
	if !p.enabled {
		return RunAuthorization{}, RefusalProjectNotAuthorized
	}
	if claimVersion == 0 {
		return RunAuthorization{}, RefusalInvalidIdentity
	}
	if !p.HoldsRunner(role, runner.ID()) {
		return RunAuthorization{}, RefusalRunnerNotAuthorized
	}
	return RunAuthorization{
		target:               target,
		role:                 role,
		runnerID:             runner.ID(),
		runnerGeneration:     runner.Generation(),
		claimVersion:         claimVersion,
		authorizationVersion: p.authorizationVersion,
		historyPolicyVersion: p.historyPolicyVersion,
	}, nil
}

// RunAuthorization is an immutable snapshot bound to one run and one runner
// incarnation. Revalidate it against the current policy before every privileged
// action and before accepting runner output.
type RunAuthorization struct {
	target               RunTarget
	role                 RunRole
	runnerID             string
	runnerGeneration     uint64
	claimVersion         uint64
	authorizationVersion uint64
	historyPolicyVersion uint64
}

// Target is the run this snapshot was issued for.
func (a RunAuthorization) Target() RunTarget { return a.target }

// Role is the role this snapshot was issued for.
func (a RunAuthorization) Role() RunRole { return a.role }

// AuthorizeAction revalidates the snapshot against the current policy and then
// checks the action against the snapshot's role.
//
// The role check is a switch rather than a negation: an action added later
// falls into ActionNotAuthorized by default, and a role added later must not
// accidentally acquire an existing action.
func (a RunAuthorization) AuthorizeAction(current *ProjectAuthorization, target RunTarget, runner VerifiedRunner, claimVersion uint64, action RunAction) error {
	if !target.equal(a.target) || target.ProjectID != current.projectID {
		return RefusalTargetMismatch
	}
	if !current.enabled || current.authorizationVersion != a.authorizationVersion {
		return RefusalAuthorizationChanged
	}
	if runner.ID() != a.runnerID || runner.Generation() != a.runnerGeneration {
		return RefusalStaleRunnerIdentity
	}
	if claimVersion != a.claimVersion {
		return RefusalStaleExecutionClaim
	}
	if !current.HoldsRunner(a.role, a.runnerID) {
		return RefusalRunnerNotAuthorized
	}
	switch action {
	case RunActionPlan:
		if a.role == RunRolePlanner {
			return nil
		}
	case RunActionExecute:
		if a.role == RunRoleExecutor {
			return nil
		}
	case RunActionReview:
		if a.role == RunRoleReviewer {
			return nil
		}
	case RunActionStoreHistory:
		if !current.historyCapture || current.historyPolicyVersion != a.historyPolicyVersion {
			return RefusalHistoryPolicyChanged
		}
		return nil
	}
	return RefusalActionNotAuthorized
}

// GrantHistoryWrite runs the StoreHistory decision and, only if it passes,
// issues a history write grant.
//
// This is the sole wiring point between TASK-03 authorisation and TASK-05
// storage: the storage layer stops accepting a caller-declared version and
// requires the grant issued here instead.
func (a RunAuthorization) GrantHistoryWrite(current *ProjectAuthorization, target RunTarget, runner VerifiedRunner, claimVersion uint64) (HistoryWriteGrant, error) {
	if err := a.AuthorizeAction(current, target, runner, claimVersion, RunActionStoreHistory); err != nil {
		return HistoryWriteGrant{}, err
	}
	return HistoryWriteGrant{
		projectID:            a.target.ProjectID,
		runID:                a.target.RunID,
		authorizationVersion: a.authorizationVersion,
		historyPolicyVersion: a.historyPolicyVersion,
		runnerID:             a.runnerID,
		runnerGeneration:     a.runnerGeneration,
	}, nil
}

// HistoryWriteGrant is an unforgeable proof that one StoreHistory decision
// passed.
//
// Why it has to exist: the encrypted-segment store takes a bare
// authorizationVersion and historyPolicyVersion, and a caller can fill in
// whatever it likes. A version number does not prove that this write was ever
// authorised. This type has no exported fields and no constructor of its own, so
// it can only come from GrantHistoryWrite.
//
// It is still not an execution permit: holding it means "this moment, this run,
// this runner generation, this claim may write history". The versions must be
// rechecked against the current policy before the write.
type HistoryWriteGrant struct {
	projectID            string
	runID                string
	authorizationVersion uint64
	historyPolicyVersion uint64
	runnerID             string
	runnerGeneration     uint64
}

// ProjectID is the project the grant was issued for.
func (g HistoryWriteGrant) ProjectID() string { return g.projectID }

// RunID is the run the grant was issued for.
func (g HistoryWriteGrant) RunID() string { return g.runID }

// AuthorizationVersion is the version the grant was issued under.
func (g HistoryWriteGrant) AuthorizationVersion() uint64 { return g.authorizationVersion }

// HistoryPolicyVersion is the history opt-in version the grant carries.
func (g HistoryWriteGrant) HistoryPolicyVersion() uint64 { return g.historyPolicyVersion }

// RunnerID is the runner the grant was issued to.
func (g HistoryWriteGrant) RunnerID() string { return g.runnerID }

// RunnerGeneration is the runner incarnation the grant was issued to.
func (g HistoryWriteGrant) RunnerGeneration() uint64 { return g.runnerGeneration }

// EnsureCurrent rechecks the grant against the CURRENT policy before a write.
//
// The index records "this segment was written under which authorisation", and
// that record does not change when the user later turns capture off or revokes
// the runner. The grant does not change either: both are frozen at issue time.
// So "the policy moved on after issue" is something only the current policy
// knows, and a write that skipped this check would honour a withdrawn consent
// indefinitely.
//
// It fails closed: capture off, either version moved, or the runner no longer
// holds the role, and the grant is dead.
func (g HistoryWriteGrant) EnsureCurrent(current *ProjectAuthorization, role RunRole) error {
	if current.projectID != g.projectID {
		return RefusalTargetMismatch
	}
	if !current.enabled || !current.historyCapture {
		return RefusalHistoryPolicyChanged
	}
	if current.authorizationVersion != g.authorizationVersion ||
		current.historyPolicyVersion != g.historyPolicyVersion {
		return RefusalHistoryPolicyChanged
	}
	if !current.HoldsRunner(role, g.runnerID) {
		return RefusalRunnerNotAuthorized
	}
	return nil
}

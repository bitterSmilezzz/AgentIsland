package managedrun

import (
	"strings"
	"testing"
)

func runnerFixture(t *testing.T, id string, generation uint64) VerifiedRunner {
	t.Helper()
	verified, err := NewVerifiedRunner(id, generation)
	if err != nil {
		t.Fatalf("fixture runner %q/%d: %v", id, generation, err)
	}
	return verified
}

func targetFixture(t *testing.T, project, task, run string) RunTarget {
	t.Helper()
	target, err := NewRunTarget(project, task, run)
	if err != nil {
		t.Fatalf("fixture target: %v", err)
	}
	return target
}

func enabledProject(t *testing.T, role RunRole, runner VerifiedRunner) *ProjectAuthorization {
	t.Helper()
	project, err := NewProjectAuthorization("project-1")
	if err != nil {
		t.Fatalf("fixture project: %v", err)
	}
	if err := project.GrantRunner(role, runner); err != nil {
		t.Fatalf("grant: %v", err)
	}
	if err := project.SetEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	return project
}

func TestAHistoryWriteGrantNeedsCaptureOnAndTheMatchingRunner(t *testing.T) {
	executor := runnerFixture(t, "runner-exec", 1)
	project := enabledProject(t, RunRoleExecutor, executor)
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	issued, err := project.AuthorizeRun(runTarget, RunRoleExecutor, executor, 1)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if _, err := issued.GrantHistoryWrite(project, runTarget, executor, 1); err != RefusalHistoryPolicyChanged {
		t.Fatalf("capture is off, so the grant must be refused: %v", err)
	}
	if err := project.SetHistoryCaptureEnabled(true); err != nil {
		t.Fatalf("opt in: %v", err)
	}
	// Turning capture on steps only the history version, so the old snapshot
	// reports "history policy changed" rather than the vaguer "authorization
	// changed". Reporting precisely is what keeps "capture was turned off"
	// distinguishable from "permission was revoked".
	if _, err := issued.GrantHistoryWrite(project, runTarget, executor, 1); err != RefusalHistoryPolicyChanged {
		t.Fatalf("a snapshot issued before the opt-in must not write history: %v", err)
	}
	fresh, err := project.AuthorizeRun(runTarget, RunRoleExecutor, executor, 1)
	if err != nil {
		t.Fatalf("re-authorize: %v", err)
	}
	grant, err := fresh.GrantHistoryWrite(project, runTarget, executor, 1)
	if err != nil {
		t.Fatalf("grant after opt-in: %v", err)
	}
	if grant.ProjectID() != "project-1" || grant.RunID() != "run-1" {
		t.Fatalf("grant identity: %q %q", grant.ProjectID(), grant.RunID())
	}
	if grant.HistoryPolicyVersion() != 2 {
		t.Fatalf("history version: %d", grant.HistoryPolicyVersion())
	}
	if grant.RunnerID() != "runner-exec" || grant.RunnerGeneration() != 1 {
		t.Fatalf("grant runner: %q %d", grant.RunnerID(), grant.RunnerGeneration())
	}
}

func TestAHistoryWriteGrantRefusesAStaleRunnerClaimOrTarget(t *testing.T) {
	executor := runnerFixture(t, "runner-exec", 1)
	project := enabledProject(t, RunRoleExecutor, executor)
	if err := project.SetHistoryCaptureEnabled(true); err != nil {
		t.Fatalf("opt in: %v", err)
	}
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	issued, err := project.AuthorizeRun(runTarget, RunRoleExecutor, executor, 7)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	restarted := runnerFixture(t, "runner-exec", 2)
	if _, err := issued.GrantHistoryWrite(project, runTarget, restarted, 7); err != RefusalStaleRunnerIdentity {
		t.Fatalf("a restarted runner must not inherit the grant: %v", err)
	}
	if _, err := issued.GrantHistoryWrite(project, runTarget, executor, 8); err != RefusalStaleExecutionClaim {
		t.Fatalf("a reclaimed claim must not inherit the grant: %v", err)
	}
	otherRun := targetFixture(t, "project-1", "task-1", "run-2")
	if _, err := issued.GrantHistoryWrite(project, otherRun, executor, 7); err != RefusalTargetMismatch {
		t.Fatalf("another run: %v", err)
	}
	otherTask := targetFixture(t, "project-1", "task-2", "run-1")
	if _, err := issued.GrantHistoryWrite(project, otherTask, executor, 7); err != RefusalTargetMismatch {
		t.Fatalf("another task: %v", err)
	}
	otherProject := targetFixture(t, "project-2", "task-1", "run-1")
	if _, err := issued.GrantHistoryWrite(project, otherProject, executor, 7); err != RefusalTargetMismatch {
		t.Fatalf("another project: %v", err)
	}
}

func TestRevokingTheRunnerWithdrawsFutureHistoryGrants(t *testing.T) {
	executor := runnerFixture(t, "runner-exec", 1)
	project := enabledProject(t, RunRoleExecutor, executor)
	if err := project.SetHistoryCaptureEnabled(true); err != nil {
		t.Fatalf("opt in: %v", err)
	}
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	issued, err := project.AuthorizeRun(runTarget, RunRoleExecutor, executor, 1)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if _, err := issued.GrantHistoryWrite(project, runTarget, executor, 1); err != nil {
		t.Fatalf("grant before revocation: %v", err)
	}
	if err := project.RevokeRunner(RunRoleExecutor, "runner-exec"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := issued.GrantHistoryWrite(project, runTarget, executor, 1); err != RefusalAuthorizationChanged {
		t.Fatalf("revocation must withdraw the grant: %v", err)
	}
}

func TestAnEmptyClaimVersionIsRefused(t *testing.T) {
	// Zero means "no claim version was presented". Treating it as the first
	// generation would let a caller that forgot to pass one hold a snapshot that
	// matches a real claim-0 claim later.
	planner := runnerFixture(t, "planner-1", 1)
	project := enabledProject(t, RunRolePlanner, planner)
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	if _, err := project.AuthorizeRun(runTarget, RunRolePlanner, planner, 0); err != RefusalInvalidIdentity {
		t.Fatalf("claim version zero was accepted: %v", err)
	}
	// And it is not a quirk of the project: the same run with a real claim
	// version does bind, so the refusal above is about the claim and not about
	// the target or the runner.
	if _, err := project.AuthorizeRun(runTarget, RunRolePlanner, planner, 1); err != nil {
		t.Fatalf("a real claim version was refused: %v", err)
	}
}

func TestANewProjectRunsAndStoresNothing(t *testing.T) {
	runner := runnerFixture(t, "runner-1", 1)
	project, err := NewProjectAuthorization("project-1")
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if project.Enabled() || project.HistoryCaptureEnabled() {
		t.Fatal("a new project must begin closed")
	}
	if project.AuthorizationVersion() != 1 || project.HistoryPolicyVersion() != 1 {
		t.Fatalf("versions: %d %d", project.AuthorizationVersion(), project.HistoryPolicyVersion())
	}
	if _, err := project.AuthorizeRun(targetFixture(t, "project-1", "task-1", "run-1"), RunRolePlanner, runner, 1); err != RefusalProjectNotAuthorized {
		t.Fatalf("a closed project authorized a run: %v", err)
	}
	// Capture cannot be opted into before the project itself is enabled: an
	// opt-in that silently queues collection is worse than a refusal.
	if err := project.SetHistoryCaptureEnabled(true); err != RefusalProjectNotAuthorized {
		t.Fatalf("capture opt-in on a closed project: %v", err)
	}
	if project.HistoryCaptureEnabled() {
		t.Fatal("the refused opt-in still took effect")
	}
}

func TestOnlyTheGrantedRunnerAndRoleCanBindAndAct(t *testing.T) {
	planner := runnerFixture(t, "planner-1", 2)
	other := runnerFixture(t, "planner-2", 1)
	project := enabledProject(t, RunRolePlanner, planner)
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	snapshot, err := project.AuthorizeRun(runTarget, RunRolePlanner, planner, 7)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if _, err := project.AuthorizeRun(runTarget, RunRoleExecutor, planner, 7); err != RefusalRunnerNotAuthorized {
		t.Fatalf("a planner must not bind an executor run: %v", err)
	}
	if _, err := project.AuthorizeRun(runTarget, RunRolePlanner, other, 7); err != RefusalRunnerNotAuthorized {
		t.Fatalf("a runner that was never granted bound a run: %v", err)
	}
	if err := snapshot.AuthorizeAction(project, runTarget, planner, 7, RunActionPlan); err != nil {
		t.Fatalf("planning: %v", err)
	}
	if err := snapshot.AuthorizeAction(project, runTarget, planner, 7, RunActionExecute); err != RefusalActionNotAuthorized {
		t.Fatalf("a planner executed: %v", err)
	}
	// Review is a third role: holding a planner snapshot must not grant it.
	if err := snapshot.AuthorizeAction(project, runTarget, planner, 7, RunActionReview); err != RefusalActionNotAuthorized {
		t.Fatalf("a planner reviewed: %v", err)
	}
}

func TestGrantsAreBoundToTheExactProjectTaskAndRun(t *testing.T) {
	planner := runnerFixture(t, "planner-1", 1)
	project := enabledProject(t, RunRolePlanner, planner)
	bound := targetFixture(t, "project-1", "task-1", "run-1")
	snapshot, err := project.AuthorizeRun(bound, RunRolePlanner, planner, 1)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	substitutions := []RunTarget{
		targetFixture(t, "project-2", "task-1", "run-1"),
		targetFixture(t, "project-1", "task-2", "run-1"),
		targetFixture(t, "project-1", "task-1", "run-2"),
	}
	for index, substituted := range substitutions {
		if err := snapshot.AuthorizeAction(project, substituted, planner, 1, RunActionPlan); err != RefusalTargetMismatch {
			t.Fatalf("substitution %d was accepted: %v", index, err)
		}
	}
}

func TestRevocationAndScopeChangesInvalidateExistingGrants(t *testing.T) {
	planner := runnerFixture(t, "planner-1", 1)
	project := enabledProject(t, RunRolePlanner, planner)
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	snapshot, err := project.AuthorizeRun(runTarget, RunRolePlanner, planner, 1)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if err := project.RevokeRunner(RunRolePlanner, "planner-1"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if err := snapshot.AuthorizeAction(project, runTarget, planner, 1, RunActionPlan); err != RefusalAuthorizationChanged {
		t.Fatalf("revocation must invalidate the snapshot: %v", err)
	}
	if err := project.GrantRunner(RunRolePlanner, planner); err != nil {
		t.Fatalf("re-grant: %v", err)
	}
	current, err := project.AuthorizeRun(runTarget, RunRolePlanner, planner, 2)
	if err != nil {
		t.Fatalf("re-authorize: %v", err)
	}
	if err := project.SetEnabled(false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if err := current.AuthorizeAction(project, runTarget, planner, 2, RunActionPlan); err != RefusalAuthorizationChanged {
		t.Fatalf("closing the project must invalidate the snapshot: %v", err)
	}
}

func TestHistoryNeedsItsOwnOptInAndItsOwnFreshPolicyVersion(t *testing.T) {
	planner := runnerFixture(t, "planner-1", 1)
	project := enabledProject(t, RunRolePlanner, planner)
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	beforeOptIn, err := project.AuthorizeRun(runTarget, RunRolePlanner, planner, 3)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if err := beforeOptIn.AuthorizeAction(project, runTarget, planner, 3, RunActionStoreHistory); err != RefusalHistoryPolicyChanged {
		t.Fatalf("history before opt-in: %v", err)
	}
	if err := project.SetHistoryCaptureEnabled(true); err != nil {
		t.Fatalf("opt in: %v", err)
	}
	optedIn, err := project.AuthorizeRun(runTarget, RunRolePlanner, planner, 4)
	if err != nil {
		t.Fatalf("re-authorize: %v", err)
	}
	if err := optedIn.AuthorizeAction(project, runTarget, planner, 4, RunActionStoreHistory); err != nil {
		t.Fatalf("history after opt-in: %v", err)
	}
	if err := project.SetHistoryCaptureEnabled(false); err != nil {
		t.Fatalf("opt out: %v", err)
	}
	if err := optedIn.AuthorizeAction(project, runTarget, planner, 4, RunActionStoreHistory); err != RefusalHistoryPolicyChanged {
		t.Fatalf("history after opt-out: %v", err)
	}
	// History is its own consent: turning capture off must not revoke planning.
	if err := optedIn.AuthorizeAction(project, runTarget, planner, 4, RunActionPlan); err != nil {
		t.Fatalf("planning after opt-out must still work: %v", err)
	}
}

func TestRestartsAndReclaimedClaimsFenceLateActions(t *testing.T) {
	oldRunner := runnerFixture(t, "executor-1", 1)
	restarted := runnerFixture(t, "executor-1", 2)
	project := enabledProject(t, RunRoleExecutor, oldRunner)
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	snapshot, err := project.AuthorizeRun(runTarget, RunRoleExecutor, oldRunner, 9)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if err := snapshot.AuthorizeAction(project, runTarget, restarted, 9, RunActionExecute); err != RefusalStaleRunnerIdentity {
		t.Fatalf("generation 2 inherited generation 1's snapshot: %v", err)
	}
	if err := snapshot.AuthorizeAction(project, runTarget, oldRunner, 10, RunActionExecute); err != RefusalStaleExecutionClaim {
		t.Fatalf("a reclaimed claim kept acting: %v", err)
	}
}

func TestIdempotentScopeChangesDoNotStepAVersion(t *testing.T) {
	// A redundant click must not invalidate every live run, so re-granting an
	// existing pair and re-setting an existing flag are no-ops. The refusals are
	// separate: revoking what was never granted is also a no-op.
	planner := runnerFixture(t, "planner-1", 1)
	project := enabledProject(t, RunRolePlanner, planner)
	authorization := project.AuthorizationVersion()
	if err := project.GrantRunner(RunRolePlanner, planner); err != nil {
		t.Fatalf("re-grant: %v", err)
	}
	if project.AuthorizationVersion() != authorization {
		t.Fatalf("an idempotent grant stepped the version: %d -> %d", authorization, project.AuthorizationVersion())
	}
	if err := project.RevokeRunner(RunRolePlanner, "never-granted"); err != nil {
		t.Fatalf("revoking what was never granted: %v", err)
	}
	if project.AuthorizationVersion() != authorization {
		t.Fatalf("a no-op revocation stepped the version: %d", project.AuthorizationVersion())
	}
	if err := project.SetEnabled(true); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if project.AuthorizationVersion() != authorization {
		t.Fatalf("a redundant enable stepped the version: %d", project.AuthorizationVersion())
	}
	history := project.HistoryPolicyVersion()
	if err := project.SetHistoryCaptureEnabled(false); err != nil {
		t.Fatalf("re-opt-out: %v", err)
	}
	if project.HistoryPolicyVersion() != history {
		t.Fatalf("a redundant opt-out stepped the history version: %d", project.HistoryPolicyVersion())
	}
}

func TestTheVersionExhaustionRefusesInsteadOfWrapping(t *testing.T) {
	// A wrapped counter would let a stale snapshot match a new grant exactly. The
	// refusal keeps the existing scope intact, so what already works keeps
	// working; only the change that would need a new version is refused.
	//
	// The project is built with the counter already at the ceiling, so the
	// snapshot is issued under the same version the exhausted project holds.
	// Mutating the field after issuing would test a project that never issued
	// the snapshot in the first place.
	planner := runnerFixture(t, "planner-1", 1)
	project, err := NewProjectAuthorization("project-1")
	if err != nil {
		t.Fatalf("project: %v", err)
	}
	if err := project.GrantRunner(RunRolePlanner, planner); err != nil {
		t.Fatalf("grant: %v", err)
	}
	if err := project.SetEnabled(true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	project.authorizationVersion = maxRunVersion
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	snapshot, err := project.AuthorizeRun(runTarget, RunRolePlanner, planner, 1)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	other := runnerFixture(t, "planner-2", 1)
	if err := project.GrantRunner(RunRolePlanner, other); err != RefusalRunVersionExhausted {
		t.Fatalf("exhausted version granted a runner: %v", err)
	}
	if err := project.SetEnabled(false); err != RefusalRunVersionExhausted {
		t.Fatalf("exhausted version closed the project: %v", err)
	}
	if err := project.RevokeRunner(RunRolePlanner, "planner-1"); err != RefusalRunVersionExhausted {
		t.Fatalf("exhausted version revoked a runner: %v", err)
	}
	if project.AuthorizationVersion() != maxRunVersion {
		t.Fatalf("the refused change still moved the version: %d", project.AuthorizationVersion())
	}
	// The issued snapshot still matches, because the counter neither wrapped nor
	// moved: the refusal left the scope exactly as it was.
	if err := snapshot.AuthorizeAction(project, runTarget, planner, 1, RunActionPlan); err != nil {
		t.Fatalf("the existing scope must keep working: %v", err)
	}
	// The history counter is separate, and exhausted on its own.
	project.historyPolicyVersion = maxRunVersion
	if err := project.SetHistoryCaptureEnabled(true); err != RefusalRunVersionExhausted {
		t.Fatalf("exhausted history version opted in: %v", err)
	}
	if project.HistoryPolicyVersion() != maxRunVersion {
		t.Fatalf("the refused opt-in still moved the history version: %d", project.HistoryPolicyVersion())
	}
	if project.HistoryCaptureEnabled() {
		t.Fatal("the refused opt-in still took effect")
	}
}

func TestIdentifiersAreOpaque(t *testing.T) {
	cases := []struct {
		name string
		id   string
	}{
		{"empty", ""},
		{"too long", strings.Repeat("a", maxRunIdentifierLength+1)},
		{"path separator", "project/1"},
		{"traversal", "project..1"},
		{"space", "project 1"},
		{"absolute path", "/Users/someone/project"},
		{"home relative", "~/project"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if _, err := NewRunTarget(item.id, "task-1", "run-1"); err != RefusalInvalidIdentity {
				t.Fatalf("a target accepted the id: %v", err)
			}
			if _, err := NewProjectAuthorization(item.id); err != RefusalInvalidIdentity {
				t.Fatalf("a project accepted the id: %v", err)
			}
			if _, err := NewVerifiedRunner(item.id, 1); err != RefusalInvalidIdentity {
				t.Fatalf("a runner accepted the id: %v", err)
			}
		})
	}
	if _, err := NewVerifiedRunner("runner-1", 0); err != RefusalInvalidIdentity {
		t.Fatalf("generation zero was accepted: %v", err)
	}
	// A display name is not an identity, but a plausible opaque id must pass so
	// the refusal is about the shape and not about the name.
	if _, err := NewRunTarget("proj_1:a.b-2", "task-1", "run-1"); err != nil {
		t.Fatalf("a valid opaque id was refused: %v", err)
	}
}

func TestAHistoryGrantDiesWhenCaptureIsTurnedOffAfterIssue(t *testing.T) {
	// The index and the grant are both frozen at issue time; only the current
	// policy knows the consent was withdrawn. Without EnsureCurrent a write
	// would honour a revoked consent indefinitely.
	executor := runnerFixture(t, "runner-exec", 1)
	project := enabledProject(t, RunRoleExecutor, executor)
	if err := project.SetHistoryCaptureEnabled(true); err != nil {
		t.Fatalf("opt in: %v", err)
	}
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	snapshot, err := project.AuthorizeRun(runTarget, RunRoleExecutor, executor, 1)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	grant, err := snapshot.GrantHistoryWrite(project, runTarget, executor, 1)
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if err := grant.EnsureCurrent(project, RunRoleExecutor); err != nil {
		t.Fatalf("the grant must be usable while the consent holds: %v", err)
	}
	if err := project.SetHistoryCaptureEnabled(false); err != nil {
		t.Fatalf("opt out: %v", err)
	}
	if err := grant.EnsureCurrent(project, RunRoleExecutor); err != RefusalHistoryPolicyChanged {
		t.Fatalf("a withdrawn consent still honoured the grant: %v", err)
	}
	// And re-issuing cannot resurrect it: the grant's versions are old.
	if err := project.RevokeRunner(RunRoleExecutor, "runner-exec"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if err := grant.EnsureCurrent(project, RunRoleExecutor); err == nil {
		t.Fatal("a grant survived revocation")
	}
}

func TestAHistoryGrantDiesWhenTheScopeWidensButCaptureStaysOn(t *testing.T) {
	// The version comparison is the only line that can catch this: capture is
	// still on, and the runner that holds the grant is still granted, so every
	// other check in EnsureCurrent passes. Issuing a SECOND runner a scope that
	// the grant was not written under must therefore invalidate it — otherwise
	// a run authorised under the narrower policy would keep writing history
	// after the user widened what the project may do.
	executor := runnerFixture(t, "runner-exec", 1)
	project := enabledProject(t, RunRoleExecutor, executor)
	if err := project.SetHistoryCaptureEnabled(true); err != nil {
		t.Fatalf("opt in: %v", err)
	}
	runTarget := targetFixture(t, "project-1", "task-1", "run-1")
	snapshot, err := project.AuthorizeRun(runTarget, RunRoleExecutor, executor, 1)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	grant, err := snapshot.GrantHistoryWrite(project, runTarget, executor, 1)
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	second := runnerFixture(t, "runner-exec-2", 1)
	if err := project.GrantRunner(RunRoleExecutor, second); err != nil {
		t.Fatalf("grant second runner: %v", err)
	}
	if !project.HistoryCaptureEnabled() {
		t.Fatal("this case is meaningless unless capture stayed on")
	}
	if !project.HoldsRunner(RunRoleExecutor, "runner-exec") {
		t.Fatal("this case is meaningless unless the original runner still holds the role")
	}
	if err := grant.EnsureCurrent(project, RunRoleExecutor); err != RefusalHistoryPolicyChanged {
		t.Fatalf("a widened scope still honoured the grant: %v", err)
	}
}

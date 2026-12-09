package managedrun

import "strings"

// TASK-03: the plan for recovering runs after a restart. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/managed_run_record.rs
// (plan_recovery). The archive's three rules, kept as they are:
//
//  1. deciding is separate from writing — this returns a report and writes
//     nothing;
//  2. a record that cannot be read produces no decision — missing information
//     never changes somebody else's state;
//  3. the report has four classes. Merging "unknown" into "nothing to do" is
//     how a corrupted record becomes a silently ignored orphan.

// OrphanAfterRestart is the reason recorded when a run's record still says
// executing while its lease has expired.
const OrphanAfterRestart = "run still executing after restart"

// RunRecord is the little that is persisted about one run. The fields are
// deliberately few: only what a restart has to decide on.
type RunRecord struct {
	RunID        string
	Stage        string
	ClaimVersion uint64
	Termination  *string
	UpdatedAtMs  int64
}

// RecordLookup is the result of reading one record. Three outcomes, kept apart
// for the same reason the lease scan keeps them apart.
type RecordLookup struct {
	Record           *RunRecord
	Missing          bool
	UnreadableReason string
}

// LookupRunRecord is how the caller reads a record. It is a function so the
// plan never touches the filesystem.
type LookupRunRecord func(runID string) RecordLookup

// RecoveryReport separates the four outcomes. Reclaimed carries a reason so a
// report can say why; Unknown carries a code because "we could not tell" is
// not one thing.
type RecoveryReport struct {
	Reclaimed []RecoveredRun
	Alive     []string
	Untouched []string
	Unknown   []UnknownRun
}

type RecoveredRun struct {
	RunID  string
	Reason string
}

type UnknownRun struct {
	RunID  string
	Reason string
}

// LeaseSweep is what the lease scan already decided, before any record is read.
type LeaseSweep struct {
	Alive     []string
	Untouched []string
	Unknown   []UnknownRun
	Orphaned  []string
}

// PlanRecovery turns a lease sweep plus a record lookup into the recovery
// report. It writes nothing: the caller decides whether to apply the
// reclaimed class.
func PlanRecovery(sweep LeaseSweep, lookup LookupRunRecord) RecoveryReport {
	report := RecoveryReport{}
	for _, runID := range sweep.Alive {
		report.Alive = append(report.Alive, runID)
	}
	for _, runID := range sweep.Untouched {
		report.Untouched = append(report.Untouched, runID)
	}
	for _, unknown := range sweep.Unknown {
		report.Unknown = append(report.Unknown, unknown)
	}
	for _, runID := range sweep.Orphaned {
		if lookup == nil {
			report.Unknown = append(report.Unknown, UnknownRun{RunID: runID, Reason: "record_unreadable"})
			continue
		}
		result := lookup(runID)
		if result.UnreadableReason != "" {
			report.Unknown = append(report.Unknown, UnknownRun{RunID: runID, Reason: result.UnreadableReason})
			continue
		}
		if result.Missing || result.Record == nil {
			// A lease with no record may mean the record was cleaned up. Do not
			// guess: a wrong guess here would rewrite a live run's state.
			report.Unknown = append(report.Unknown, UnknownRun{RunID: runID, Reason: "record_missing"})
			continue
		}
		record := *result.Record
		if record.RunID != runID {
			// The file name and the record disagree: hand it to a human instead
			// of picking one of the two.
			report.Unknown = append(report.Unknown, UnknownRun{RunID: runID, Reason: "record_identity_mismatch"})
			continue
		}
		// The record carries a stage, not a renewal time and not a pid. The
		// question here is "should this stage be reclaimed", and the lease
		// freshness was already decided above — reusing Reconcile would answer
		// with pid-absence reasons that do not apply.
		switch strings.TrimSpace(record.Stage) {
		case string(Executing):
			report.Reclaimed = append(report.Reclaimed, RecoveredRun{RunID: runID, Reason: OrphanAfterRestart})
		case string(Completed), string(Failed), string(Closed), string(Queued), string(Planning), string(Confirming), string(Reviewing):
			// The record says it is no longer executing. Trust the record: stage
			// advances are written by the supervisor on purpose, which makes them
			// stronger evidence than a leftover lease.
			report.Untouched = append(report.Untouched, runID)
		default:
			report.Unknown = append(report.Unknown, UnknownRun{RunID: runID, Reason: "record_unknown_stage"})
		}
	}
	return report
}

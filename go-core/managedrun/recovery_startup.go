package managedrun

import "errors"

type RecoveryOutcome struct {
	Reclaimed     []string
	Alive         []string
	Untouched     []string
	Unknown       []UnknownRun
	LeasesCleared int
	ClearFailures []string
}

var ErrRecoveryLeaseScan = errors.New("recovery_lease_scan_failed")

func RecoverOnStartup(leases *LeaseStore, records *RecordStore, nowMs int64) (RecoveryOutcome, error) {
	outcome := RecoveryOutcome{}
	if leases == nil || records == nil {
		return outcome, ErrRecoveryLeaseScan
	}
	sweep, err := leases.Sweep(nowMs)
	if err != nil {
		return outcome, ErrRecoveryLeaseScan
	}
	report := PlanRecovery(sweep, records.Lookup)
	reclaimed, err := records.ApplyRecovery(report, nowMs)
	if err != nil {
		return outcome, err
	}
	outcome.Reclaimed = reclaimed
	outcome.Alive = report.Alive
	outcome.Untouched = report.Untouched
	outcome.Unknown = report.Unknown
	var clearIDs []string
	for _, r := range report.Reclaimed {
		clearIDs = append(clearIDs, r.RunID)
	}
	clearIDs = append(clearIDs, report.Untouched...)
	for _, runID := range clearIDs {
		if err := leases.Clear(runID); err != nil {
			outcome.ClearFailures = append(outcome.ClearFailures, runID)
			continue
		}
		outcome.LeasesCleared++
	}
	return outcome, nil
}

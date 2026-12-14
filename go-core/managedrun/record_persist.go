package managedrun

// RecordPersister mirrors lifecycle state to disk for restart recovery.
type RecordPersister interface {
	Persist(record *RunRecord) error
}

func (s *RecordStore) Persist(record *RunRecord) error { return s.Write(record) }

func terminationForRecord(l Lifecycle) *string {
	if !l.Stage.Terminal() {
		return nil
	}
	t := l.Termination
	if t.Error != "" {
		s := t.Error
		return &s
	}
	if t.Code != "" {
		s := t.Code
		return &s
	}
	s := string(l.Stage)
	return &s
}

func (s *SupervisedRun) recordSnapshot() *RunRecord {
	if s.runID == "" {
		return nil
	}
	return &RunRecord{
		RunID:        s.runID,
		Stage:        string(s.Lifecycle.Stage),
		ClaimVersion: s.Lifecycle.ClaimVersion,
		Termination:  terminationForRecord(s.Lifecycle),
		UpdatedAtMs:  s.lastNowMs,
	}
}

func (s *SupervisedRun) flushRecord() error {
	if s.recordPersist == nil {
		return nil
	}
	rec := s.recordSnapshot()
	if rec == nil {
		return nil
	}
	return s.recordPersist.Persist(rec)
}

func (s *SupervisedRun) flushDisk() error {
	if err := s.flushLease(); err != nil {
		return err
	}
	return s.flushRecord()
}

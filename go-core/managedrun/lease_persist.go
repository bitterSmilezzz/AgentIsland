package managedrun

// LeasePersister mirrors a lease to disk for crash recovery. Nil means memory only.
type LeasePersister interface {
	Persist(lease *RunLease) error
	Clear(runID string) error
}

func (s *LeaseStore) Persist(lease *RunLease) error { return s.Write(lease) }

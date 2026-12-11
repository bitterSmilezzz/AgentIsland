package managedrun

// TASK-05: the process-level gate that makes sequence allocation safe.
//
// ADR 0045 requires writes to one run to be serialised. A per-instance mutex is
// not enough: two segmentStore values over the same root would each read the
// same next_event_seq and allocate overlapping sequences. The gate is therefore
// keyed by the run directory, not by the struct.
//
// The lock is in-process only. A cross-process lock needs a decision about what
// participates (a second process, a second machine, or neither), and there is no
// second writer today: this package has no product entry point. When one arrives,
// the file lock belongs beside this gate and not inside it.

import (
	"sync"
)

var (
	runDirGatesMu sync.Mutex
	runDirGates   = map[string]*sync.Mutex{}
)

func lockRunDir(dir string) (func(), error) {
	runDirGatesMu.Lock()
	gate, found := runDirGates[dir]
	if !found {
		gate = &sync.Mutex{}
		runDirGates[dir] = gate
	}
	runDirGatesMu.Unlock()
	gate.Lock()
	return gate.Unlock, nil
}

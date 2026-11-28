// Package schedule is the public surface of the Go scheduling core.
// The implementation lives in internal/schedule; this package only re-exports
// what other modules (the desktop shell) may depend on.
package schedule

import (
	"time"

	core "agentisland.local/core/internal/schedule"
)

type Snapshot = core.Snapshot
type TaskView = core.TaskView
type Store = core.Store

func OpenStore(path string) (Store, error) { return core.OpenStore(path) }

func ReadSnapshot(path string, nowMS int64, loc *time.Location) (Snapshot, error) {
	return core.ReadSnapshot(path, nowMS, loc)
}

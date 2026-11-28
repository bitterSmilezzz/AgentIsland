package uiassets

import (
	"sync"

	"agentisland.local/core/remote"
)

var remoteNotifierMu sync.Mutex

func (a *API) remoteNotifierInstance() *remote.Notifier {
	remoteNotifierMu.Lock()
	defer remoteNotifierMu.Unlock()
	if a.Notifier == nil {
		a.Notifier = remote.NewNotifier()
	}
	return a.Notifier
}

package config

import "agentisland.local/core/gateway/gatewaylock"

// fileLock adapts the gateway's advisory file lock to the Lock interface this
// package declares.
//
// The adapter exists so config does not import a platform lock itself: the
// gateway already needs one for its state directory, and a second platform
// implementation of the same advisory lock is a second thing to get wrong.
// gatewaylock.Acquire fails immediately rather than waiting, which is what a
// writer wants: a config change that silently queued behind a running serve
// would be applied at a moment nobody chose.
type fileLock struct {
	path string
	held *gatewaylock.Lock
}

// LockFor returns a Lock that guards path across processes. An empty path is
// refused instead of returning a lock that guards nothing.
func LockFor(path string) (Lock, error) {
	if path == "" {
		return nil, ErrNoLockPath
	}
	return &fileLock{path: path}, nil
}

func (l *fileLock) Lock() error {
	held, err := gatewaylock.Acquire(l.path)
	if err != nil {
		return err
	}
	l.held = held
	return nil
}

func (l *fileLock) Unlock() error {
	if l.held == nil {
		return nil
	}
	err := l.held.Release()
	l.held = nil
	return err
}

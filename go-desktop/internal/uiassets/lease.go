package uiassets

import (
	"sync"
	"time"
)

// WorkbenchLease is the native idle lease: a hidden WebView may suspend its
// JavaScript timers, so the "may I release this window" answer must come from
// the backend. An unknown or unsaved draft is never released.
type WorkbenchLease struct {
	mu    sync.Mutex
	epoch uint64
	dirty bool
}

// Created marks a freshly created window: its draft state is unknown, so it
// starts dirty until the page reports otherwise.
func (l *WorkbenchLease) Created() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch++
	l.dirty = true
}

// Shown cancels any release scheduled before this moment.
func (l *WorkbenchLease) Shown() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch++
}

// Hidden returns the epoch that identifies this hide.
func (l *WorkbenchLease) Hidden() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.epoch++
	return l.epoch
}

// CanRelease refuses stale epochs and any unsaved draft.
func (l *WorkbenchLease) CanRelease(epoch uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.epoch == epoch && !l.dirty
}

func (l *WorkbenchLease) SetDirty(dirty bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dirty = dirty
}

func (l *WorkbenchLease) Dirty() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.dirty
}

// leaseDelay is how long an idle workbench stays ready before release.
const leaseDelay = 90 * time.Second

// scheduleWorkbenchRelease releases the hidden workbench unless the draft is
// dirty or the window came back first. The check runs outside the lease lock
// because window calls dispatch to the UI thread.
func (a *API) scheduleWorkbenchRelease(epoch uint64, after func(time.Duration, func()) LeaseTimer) {
	after(leaseDelay, func() {
		if !a.Lease.CanRelease(epoch) {
			return
		}
		if a.Workbench == nil || a.Workbench.Visible() {
			return
		}
		a.Workbench.Destroy()
		a.Events.resetNavigation()
		_ = epoch
	})
}

// LeaseTimer is a cancellable scheduled callback.
type LeaseTimer interface{ Stop() bool }

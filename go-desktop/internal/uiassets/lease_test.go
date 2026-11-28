package uiassets

import (
	"testing"
	"time"
)

type manualTimer struct {
	fired   func()
	stopped bool
	delay   time.Duration
}

func (m *manualTimer) Stop() bool { m.stopped = true; return true }

func (m *manualTimer) fire() {
	if !m.stopped && m.fired != nil {
		m.fired()
	}
}

func TestWorkbenchLeaseMatchesRustEpochsAndDrafts(t *testing.T) {
	var lease WorkbenchLease
	lease.Created()
	epoch := lease.Hidden()
	if lease.CanRelease(epoch) {
		t.Fatal("an unknown draft must never be released")
	}
	lease.SetDirty(false)
	if !lease.CanRelease(epoch) {
		t.Fatal("a saved hidden workbench may be released")
	}
	lease.SetDirty(true)
	if lease.CanRelease(epoch) {
		t.Fatal("a new unsaved draft must cancel release")
	}
	lease.SetDirty(false)
	old := lease.Hidden()
	lease.Shown()
	if lease.CanRelease(old) {
		t.Fatal("reopening must invalidate the old lease")
	}
	next := lease.Hidden()
	if !lease.CanRelease(next) {
		t.Fatal("the new lease must be valid")
	}
	lease.Created()
	if lease.CanRelease(next) {
		t.Fatal("a recreated window must invalidate the lease")
	}
}

func TestHiddenWorkbenchReleasesOnlyWhenIdleAndUnchanged(t *testing.T) {
	api := navigationFixture(t)
	workbench := api.Workbench.(*fakeWindow)
	timer := &manualTimer{}
	api.After = func(delay time.Duration, callback func()) LeaseTimer {
		timer.delay, timer.fired = delay, callback
		return timer
	}
	api.Events.enqueueNavigation("Tasks")
	if response := navigationCall(t, api, "workbench", "hide_workbench", "{}"); response.Code != 200 {
		t.Fatalf("hide: %d %s", response.Code, response.Body.String())
	}
	if timer.delay != leaseDelay || workbench.destroyed {
		t.Fatalf("release was not delayed: %v %+v", timer.delay, workbench)
	}
	// A draft reported after hiding keeps the window alive.
	if response := navigationCall(t, api, "workbench", "set_workbench_draft", `{"dirty":true}`); response.Code != 200 {
		t.Fatalf("draft: %d %s", response.Code, response.Body.String())
	}
	timer.fire()
	if workbench.destroyed {
		t.Fatal("an unsaved draft was released")
	}
	if response := navigationCall(t, api, "workbench", "set_workbench_draft", `{"dirty":false}`); response.Code != 200 {
		t.Fatalf("save: %d %s", response.Code, response.Body.String())
	}
	timer.fire()
	if !workbench.destroyed || api.Events.pendingNavigation != nil {
		t.Fatal("an idle hidden workbench was not released or kept its intents")
	}
}

func TestReopeningCancelsTheScheduledRelease(t *testing.T) {
	api := navigationFixture(t)
	workbench := api.Workbench.(*fakeWindow)
	timer := &manualTimer{}
	api.After = func(delay time.Duration, callback func()) LeaseTimer {
		timer.fired = callback
		return timer
	}
	navigationCall(t, api, "workbench", "hide_workbench", "{}")
	navigationCall(t, api, "workbench", "show_workbench", "{}")
	if !workbench.visible {
		t.Fatal("reopen did not show the workbench")
	}
	timer.fire()
	if workbench.destroyed {
		t.Fatal("a stale timer destroyed the visible workbench")
	}
}

func TestDraftCommandRejectsBadArguments(t *testing.T) {
	api := navigationFixture(t)
	for _, args := range []string{`{}`, `{"dirty":"yes"}`, `{"dirty":true,"extra":1}`} {
		if response := navigationCall(t, api, "workbench", "set_workbench_draft", args); response.Code != 400 {
			t.Fatalf("%s: %d %s", args, response.Code, response.Body.String())
		}
	}
	if api.Lease.Dirty() {
		t.Fatal("a rejected argument changed the draft state")
	}
}

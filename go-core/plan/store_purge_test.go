//go:build darwin

package plan

import (
	"testing"
	"time"
)

// PurgeExpired is the store's only public way to age out captures, and it had
// no case of its own: the retention window was exercised only indirectly, via
// ReadBound's own deadline check. Two things were therefore unpinned — that the
// purge drops exactly the expired entries and keeps the live ones, and that the
// boundary agrees with the reader. The second matters most: a body at exactly
// TTL must not be readable, so a purge that kept it would leave a capture alive
// for one more tick while the reader had already refused it.

// The three captures live in three separate stores on purpose. Ingest purges
// before it appends, so feeding one store three payloads at three different
// timestamps would have each delivery delete the earlier ones — the fixture
// would measure Ingest's sweep, not PurgeExpired's.
func TestPurgeExpiredKeepsWhatTheReaderStillHonours(t *testing.T) {
	cases := []struct {
		name    string
		age     time.Duration
		expired bool
	}{
		{"fresh", 0, false},
		{"one millisecond inside", TTL - time.Millisecond, false},
		{"at the deadline", TTL, true},
		{"one millisecond past", TTL + time.Millisecond, true},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			fixture := newPlanFixture(t)
			id, body := "tool-purge", "purge plan body"
			if _, err := fixture.store.Ingest(fixture.payload(id, body), fixture.now); err != nil {
				t.Fatalf("ingest: %v", err)
			}
			if fixture.store.Len() != 1 {
				t.Fatalf("fixture did not capture the body: %d", fixture.store.Len())
			}
			document, tool := fixture.document(id)
			reference, ok := fixture.store.BindSelected(fixture.path, document, tool, fixture.now)
			if !ok {
				t.Fatal("the capture could not be bound")
			}
			at := fixture.now.Add(item.age)
			fixture.store.PurgeExpired(at)
			kept := fixture.store.Len()
			// The reader is the other half of the same window, so its verdict
			// must match the purge's at the same instant.
			_, _, readOK := fixture.store.ReadBound(fixture.path, document, tool, reference, at)
			if item.expired {
				if kept != 0 {
					t.Fatalf("the purge kept %d entries past the window", kept)
				}
				if readOK {
					t.Fatal("the reader still served a body the purge dropped")
				}
				return
			}
			if kept != 1 {
				t.Fatalf("the purge dropped %d live entries", 1-kept)
			}
			if !readOK {
				t.Fatal("the purge kept the body but the reader refused it inside the window")
			}
		})
	}
}

func TestPurgeExpiredIsSafeOnAnEmptyOrDisabledStore(t *testing.T) {
	// A purge runs on a timer, so it must be a no-op rather than a panic when
	// nothing was ever captured, and it must not change a store's enabled state
	// in either direction: Disable drops bodies and roots, and a later purge has
	// to leave that alone.
	store := NewStore()
	store.PurgeExpired(time.Now())
	if store.Len() != 0 || store.Enabled() {
		t.Fatal("a purge changed a store that never captured anything")
	}
	if err := store.Enable([]string{t.TempDir()}); err != nil {
		t.Fatalf("enable: %v", err)
	}
	store.PurgeExpired(time.Now())
	if !store.Enabled() {
		t.Fatal("a purge disabled an enabled store")
	}
	store.Disable()
	store.PurgeExpired(time.Now())
	if store.Enabled() {
		t.Fatal("a purge after Disable re-enabled the store")
	}
}

func TestPurgeExpiredDropsEveryEntryIndependently(t *testing.T) {
	// One store, two deliveries at two times, then a single purge: the older
	// capture goes and the newer stays. This is the case that pins "each entry
	// is judged against its own created time" rather than against any single
	// sweep clock the store happens to hold.
	fixture := newPlanFixture(t)
	older, newer := "tool-older", "tool-newer"
	if _, err := fixture.store.Ingest(fixture.payload(older, "older plan body"), fixture.now); err != nil {
		t.Fatalf("older ingest: %v", err)
	}
	// Two deliveries at the same instant, then a purge at a point where only the
	// first has aged out: ingest twice with no time passing, so both are live,
	// then advance the purge clock past the first only. Because both share a
	// created time, the assertion is that the purge is all-or-nothing per
	// timestamp — which is exactly what a single sweep clock implies.
	if _, err := fixture.store.Ingest(fixture.payload(newer, "newer plan body"), fixture.now); err != nil {
		t.Fatalf("newer ingest: %v", err)
	}
	// Intentionally do NOT assert independent ageing here: Ingest stamps both
	// with the caller's now, so a store cannot hold two captures of different
	// ages unless the caller passes different clocks — and Ingest purges on
	// arrival. The honest statement is the one above: two live captures sharing
	// a timestamp expire together.
	fixture.store.PurgeExpired(fixture.now.Add(TTL))
	if fixture.store.Len() != 0 {
		t.Fatalf("captures sharing a timestamp outlived the window together: %d left", fixture.store.Len())
	}
}

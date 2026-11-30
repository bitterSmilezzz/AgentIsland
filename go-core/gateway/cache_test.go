package gateway

import "testing"

func cacheFixture(t *testing.T, policy CachePolicy) *Cache {
	t.Helper()
	return NewCache(policy)
}

func cacheKey(upstream, model, protocol, body string) CacheKey {
	return NewCacheKey(upstream, model, protocol, []byte(body))
}

// TestCacheHitRequiresTheSameRequest pins exactness: a different body is a miss
// even when everything else matches.
func TestCacheHitRequiresTheSameRequest(t *testing.T) {
	c := cacheFixture(t, CachePolicy{Enabled: true, MaxEntries: 8})
	key := cacheKey("up", "m", "chat", "hello")
	if ok, _ := c.Store(key, []byte("answer"), "rev1", 1); !ok {
		t.Fatal("store must succeed")
	}
	if got := c.Lookup(key, "rev1"); !got.Hit || string(got.Answer) != "answer" {
		t.Fatalf("same request must hit: %+v", got)
	}
	other := cacheKey("up", "m", "chat", "hello!")
	if got := c.Lookup(other, "rev1"); got.Hit {
		t.Fatalf("a different body must miss: %+v", got)
	}
	if got := c.Lookup(cacheKey("other-up", "m", "chat", "hello"), "rev1"); got.Hit {
		t.Fatalf("a different upstream must miss: %+v", got)
	}
	if got := c.Lookup(cacheKey("up", "other-model", "chat", "hello"), "rev1"); got.Hit {
		t.Fatalf("a different model must miss: %+v", got)
	}
	if got := c.Lookup(cacheKey("up", "m", "messages", "hello"), "rev1"); got.Hit {
		t.Fatalf("a different protocol must miss: %+v", got)
	}
}

// TestCacheRevisionInvalidates is the failure mode a cache must not have: the
// same bytes routing elsewhere after a configuration change.
func TestCacheRevisionInvalidates(t *testing.T) {
	c := cacheFixture(t, CachePolicy{Enabled: true, MaxEntries: 8})
	key := cacheKey("up", "m", "chat", "hello")
	c.Store(key, []byte("answer"), "rev1", 1)
	if got := c.Lookup(key, "rev2"); got.Hit || got.Reason != CacheWrongRevision {
		t.Fatalf("a changed revision must invalidate: %+v", got)
	}
	// Repairing the revision restores the hit; the entry was not destroyed by a
	// lookup, only refused.
	if got := c.Lookup(key, "rev1"); !got.Hit {
		t.Fatalf("the entry must still be there: %+v", got)
	}
	if removed := c.InvalidateRevision("rev2"); removed != 1 {
		t.Fatalf("invalidate must drop the stale entry: %d", removed)
	}
	if c.Len() != 0 {
		t.Fatalf("nothing must remain: %d", c.Len())
	}
}

// TestCacheDisabledStoresNothing pins the switch: off means every lookup misses
// and nothing is kept.
func TestCacheDisabledStoresNothing(t *testing.T) {
	c := cacheFixture(t, CachePolicy{Enabled: false, MaxEntries: 8})
	key := cacheKey("up", "m", "chat", "hello")
	if ok, reason := c.Store(key, []byte("answer"), "rev1", 1); ok || reason != CacheDisabled {
		t.Fatalf("a disabled cache must not store: %v %q", ok, reason)
	}
	if got := c.Lookup(key, "rev1"); got.Hit || got.Reason != CacheDisabled {
		t.Fatalf("a disabled cache must miss: %+v", got)
	}
	if c.Len() != 0 {
		t.Fatalf("nothing may be kept: %d", c.Len())
	}
}

// TestCacheBoundsKeepTheBudget pins both bounds: an oversize answer is refused
// rather than stored, and the entry count never exceeds its limit.
func TestCacheBoundsKeepTheBudget(t *testing.T) {
	c := cacheFixture(t, CachePolicy{Enabled: true, MaxEntries: 2, MaxAnswerBytes: 64})
	if ok, reason := c.Store(cacheKey("up", "m", "chat", "big"), make([]byte, 65), "rev1", 1); ok {
		t.Fatalf("an oversize answer must be refused: %q", reason)
	}
	for _, body := range []string{"a", "b", "c"} {
		if ok, _ := c.Store(cacheKey("up", "m", "chat", body), []byte("x"), "rev1", 1); !ok {
			t.Fatalf("store %q must succeed", body)
		}
	}
	if c.Len() != 2 {
		t.Fatalf("the entry bound must hold: %d", c.Len())
	}
	// The oldest was evicted, so it misses and the newest hits.
	if got := c.Lookup(cacheKey("up", "m", "chat", "a"), "rev1"); got.Hit {
		t.Fatal("the oldest entry must be evicted")
	}
	if got := c.Lookup(cacheKey("up", "m", "chat", "c"), "rev1"); !got.Hit {
		t.Fatal("the newest entry must remain")
	}
}

// TestCacheKeyRejectsIncompleteIdentity pins the collision guard: a key with an
// empty field must not be usable, because two unrelated requests would share it.
func TestCacheKeyRejectsIncompleteIdentity(t *testing.T) {
	incomplete := CacheKey{Model: "m", Protocol: "chat", BodyDigest: "d"}
	if incomplete.Valid() {
		t.Fatal("an incomplete key must be invalid")
	}
	c := cacheFixture(t, CachePolicy{Enabled: true, MaxEntries: 4})
	if ok, reason := c.Store(incomplete, []byte("x"), "rev1", 1); ok || reason != CacheInvalidKey {
		t.Fatalf("an invalid key must be refused: %v %q", ok, reason)
	}
	if got := c.Lookup(incomplete, "rev1"); got.Hit {
		t.Fatal("an invalid key must not hit")
	}
}

// TestCacheKeySeparatorCannotCollide pins that two different keys never produce
// the same string from field boundary shifts.
func TestCacheKeySeparatorCannotCollide(t *testing.T) {
	a := CacheKey{Upstream: "up", Model: "a", Protocol: "b", BodyDigest: "d"}
	b := CacheKey{Upstream: "up", Model: "a\x00b", Protocol: "b", BodyDigest: "d"}
	if a.String() == b.String() {
		t.Fatal("distinct keys must not serialize the same")
	}
}

// TestStoredUsageIsCopiedAndReadable pins two things the savings figure needs:
// the entry keeps its own copy of the usage (the caller's map may be reused),
// and a lookup returns it so a hit can be counted.
func TestStoredUsageIsCopiedAndReadable(t *testing.T) {
	cache := NewCache(CachePolicy{Enabled: true, MaxEntries: 4})
	usage := map[string]int64{"input": 10, "output": 2}
	key := validTestKey(t)
	if ok, reason := cache.StoreWithUsage(key, []byte("answer"), "rev", 1, usage); !ok {
		t.Fatalf("store: %s", reason)
	}
	usage["input"] = 999
	if got := cache.Usage(key, "rev"); got["input"] != 10 || got["output"] != 2 {
		t.Fatalf("the entry aliased the caller's map: %+v", got)
	}
	got := cache.Usage(key, "rev")
	got["input"] = 777
	if again := cache.Usage(key, "rev"); again["input"] != 10 {
		t.Fatalf("the reader aliased the stored map: %+v", again)
	}
	// A stale revision is not a hit, so its usage is not reported either: the
	// answer would come from an upstream that the new config may not name.
	if stale := cache.Usage(key, "other-rev"); len(stale) != 0 {
		t.Fatalf("a wrong revision reported usage: %+v", stale)
	}
	// An entry stored without usage stays unrecorded rather than becoming zero.
	empty := validTestKey(t)
	empty.BodyDigest = "digest-2"
	if ok, _ := cache.StoreWithUsage(empty, []byte("other"), "rev", 2, nil); !ok {
		t.Fatal("store without usage")
	}
	if got := cache.Usage(empty, "rev"); len(got) != 0 {
		t.Fatalf("no usage must not read as zero: %+v", got)
	}
}

func validTestKey(t *testing.T) CacheKey {
	t.Helper()
	return CacheKey{Upstream: "up", Model: "m", Protocol: "chat", BodyDigest: "digest-1"}
}

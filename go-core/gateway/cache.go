package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

// CacheKey is the identity of one cacheable request. Everything that can change
// the answer is part of it, so a hit is the same answer rather than a similar
// one.
//
// The token is deliberately absent: two tokens asking the same question share
// the upstream's answer, and including the token would only fragment the cache
// while withholding nothing — the answer itself is identical.
type CacheKey struct {
	// Upstream and Model pin where the answer came from. A model name reused
	// for a different upstream is a different answer.
	Upstream string
	Model    string
	// Protocol pins the wire shape: a Chat answer and a Messages answer are not
	// interchangeable, even for the same prompt.
	Protocol string
	// BodyDigest is the digest of the exact bytes that will be sent upstream.
	BodyDigest string
}

// NewCacheKey builds the identity from the bytes that will actually be sent.
//
// The digest is over the post-conversion, post-redaction body: that is what the
// upstream will see, so it is what determines the answer. Hashing the client's
// original bytes would miss hits whenever redaction rewrote a value, and would
// risk a hit whose upstream body differed.
func NewCacheKey(upstream, model, protocol string, upstreamBody []byte) CacheKey {
	sum := sha256.Sum256(upstreamBody)
	return CacheKey{
		Upstream: strings.TrimSpace(upstream), Model: strings.TrimSpace(model),
		Protocol: strings.TrimSpace(protocol), BodyDigest: hex.EncodeToString(sum[:]),
	}
}

// String is the map key. The fields are joined with a separator that cannot
// appear in any of them, so two different keys cannot serialize the same.
func (k CacheKey) String() string {
	return strings.Join([]string{k.Upstream, k.Model, k.Protocol, k.BodyDigest}, "\x00")
}

// Valid reports whether the key is complete. An empty field would make two
// unrelated requests collide, which is worse than a miss.
func (k CacheKey) Valid() bool {
	return k.Upstream != "" && k.Model != "" && k.Protocol != "" && k.BodyDigest != ""
}

// CacheEntry is a stored answer with the revision it was stored for.
type CacheEntry struct {
	Key CacheKey
	// Answer is the exact bytes the client received.
	Answer []byte
	// Revision identifies the configuration that produced it. A configuration
	// change invalidates the entry: the same bytes may now route elsewhere.
	Revision string
	// CreatedAtMS is when it was stored, used only for the age bound.
	CreatedAtMS int64
	// Usage is what the stored answer cost when it was fetched. A hit replays
	// the answer without calling upstream, and a savings figure that did not
	// know this would have to be invented from the reply bytes. Empty means the
	// answer's usage was not recorded, which is not the same as zero tokens.
	Usage map[string]int64
}

// CachePolicy bounds what is stored and for how long.
type CachePolicy struct {
	// Enabled turns the whole cache on. False means every lookup misses and
	// nothing is stored.
	Enabled bool
	// MaxEntries bounds the number of stored answers.
	MaxEntries int
	// MaxAnswerBytes refuses to store an answer larger than this, so one huge
	// reply cannot occupy the budget meant for many small ones.
	MaxAnswerBytes int
}

// The cache refusal reasons. They are stable.
const (
	CacheDisabled      = "cache_disabled"
	CacheOversize      = "cache_oversize"
	CacheStale         = "cache_stale"
	CacheWrongRevision = "cache_revision_changed"
	CacheInvalidKey    = "cache_invalid_key"
	CacheNotStored     = "cache_not_stored"
)

// CacheLookup is the outcome of asking the cache for an answer.
type CacheLookup struct {
	Answer []byte
	Hit    bool
	// Reason says why a miss happened, so "we did not store it" and "we have
	// nothing" are told apart.
	Reason string
}

// Cache is a bounded store of exact answers, keyed by request identity.
//
// Exact means exact: there is no similarity, no partial match and no
// normalisation of the body. A semantic cache is a different feature with a
// different failure mode (a near-miss returns a wrong answer), and it is not
// emulated here.
type Cache struct {
	policy  CachePolicy
	entries map[string]CacheEntry
	order   []string // insertion order, oldest first
}

// NewCache returns a cache with the given policy.
func NewCache(policy CachePolicy) *Cache {
	return &Cache{policy: policy, entries: make(map[string]CacheEntry, maxInt(policy.MaxEntries, 0))}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Lookup returns a stored answer, checking the three things that can make a
// stored answer wrong: the request's identity, the configuration revision, and
// nothing else — the age bound is the caller's window, not a hidden expiry.
func (c *Cache) Lookup(key CacheKey, revision string) CacheLookup {
	if !c.policy.Enabled {
		return CacheLookup{Reason: CacheDisabled}
	}
	if !key.Valid() {
		return CacheLookup{Reason: CacheInvalidKey}
	}
	entry, ok := c.entries[key.String()]
	if !ok {
		return CacheLookup{Reason: CacheNotStored}
	}
	if entry.Revision != revision {
		// The configuration changed under the entry: the same bytes could now
		// route to another upstream or model, so the stored answer is no longer
		// the answer this configuration produces.
		return CacheLookup{Reason: CacheWrongRevision}
	}
	return CacheLookup{Answer: entry.Answer, Hit: true}
}

// Store keeps an answer under its key.
//
// A key that already exists is updated in place rather than duplicated, and an
// oversize answer is refused instead of stored and later evicted by accident.
func (c *Cache) Store(key CacheKey, answer []byte, revision string, nowMS int64) (bool, string) {
	return c.StoreWithUsage(key, answer, revision, nowMS, nil)
}

// StoreWithUsage keeps an answer together with what it cost to fetch, so a
// later hit can be counted as an avoided upstream call rather than guessed at.
func (c *Cache) StoreWithUsage(key CacheKey, answer []byte, revision string, nowMS int64, usage map[string]int64) (bool, string) {
	if !c.policy.Enabled {
		return false, CacheDisabled
	}
	if !key.Valid() {
		return false, CacheInvalidKey
	}
	if c.policy.MaxAnswerBytes > 0 && len(answer) > c.policy.MaxAnswerBytes {
		return false, CacheOversize
	}
	if c.policy.MaxEntries <= 0 {
		return false, CacheNotStored
	}
	serialized := key.String()
	if _, exists := c.entries[serialized]; !exists {
		if len(c.entries) >= c.policy.MaxEntries {
			c.evictOldest()
		}
		c.order = append(c.order, serialized)
	}
	c.entries[serialized] = CacheEntry{Key: key, Answer: answer, Revision: revision, CreatedAtMS: nowMS,
		Usage: copyUsage(usage)}
	return true, ""
}

// copyUsage keeps the caller's map from being aliased into a stored entry.
func copyUsage(usage map[string]int64) map[string]int64 {
	if len(usage) == 0 {
		return nil
	}
	out := make(map[string]int64, len(usage))
	for k, v := range usage {
		out[k] = v
	}
	return out
}

// Usage returns what the stored answer cost when it was fetched. A miss or an
// entry stored without usage returns nil, which callers must report as "not
// recorded" rather than as zero.
func (c *Cache) Usage(key CacheKey, revision string) map[string]int64 {
	if !c.policy.Enabled || !key.Valid() {
		return nil
	}
	entry, ok := c.entries[key.String()]
	if !ok || entry.Revision != revision {
		return nil
	}
	return copyUsage(entry.Usage)
}

// evictOldest drops the oldest entry. Oldest is by insertion, not by use: a
// hit-rate driven eviction (LRU) is a tuning decision, and this slice does not
// pretend to make it.
func (c *Cache) evictOldest() {
	for len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		if _, ok := c.entries[oldest]; ok {
			delete(c.entries, oldest)
			return
		}
	}
}

// InvalidateRevision drops every entry stored under another revision.
func (c *Cache) InvalidateRevision(current string) int {
	removed := 0
	kept := c.order[:0]
	for _, serialized := range c.order {
		entry, ok := c.entries[serialized]
		if !ok {
			continue
		}
		if entry.Revision != current {
			delete(c.entries, serialized)
			removed++
			continue
		}
		kept = append(kept, serialized)
	}
	c.order = kept
	return removed
}

// Len reports the number of stored answers.
func (c *Cache) Len() int { return len(c.entries) }

// sortedKeys is used only by tests and diagnostics to compare contents without
// exposing the internal map.
func (c *Cache) sortedKeys() []string {
	out := make([]string, 0, len(c.entries))
	for key := range c.entries {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

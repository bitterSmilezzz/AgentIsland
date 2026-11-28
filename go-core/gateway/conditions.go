package gateway

import "strings"

// ConditionKind is the kind of one routing condition.
type ConditionKind string

// The condition kinds.
const (
	ConditionProject         ConditionKind = "project"
	ConditionLocalTime       ConditionKind = "local_time"
	ConditionHasImage        ConditionKind = "has_image"
	ConditionContextMentions ConditionKind = "context_mentions"
	ConditionPathWithin      ConditionKind = "path_within"
	ConditionContextDepth    ConditionKind = "context_depth"
)

// Condition is one routing condition. A fact that cannot be read never
// satisfies a condition.
type Condition struct {
	Kind ConditionKind `json:"kind"`
	// Value carries the project name or the mentioned needle.
	Value string `json:"value"`
	// StartMinutes and EndMinutes are minutes from midnight. A start greater
	// than the end means the window crosses midnight.
	StartMinutes uint16 `json:"start_minutes"`
	EndMinutes   uint16 `json:"end_minutes"`
	// Expected is the wanted image state.
	Expected bool `json:"expected"`
	// Root and Path are the directory boundary and the touched path.
	Root string `json:"root"`
	Path string `json:"path"`
	// MinTurns is the context depth threshold.
	MinTurns uint32 `json:"min_turns"`
}

// Facts are the facts a routing decision is based on. A field that cannot
// be read is nil, not a default value.
type Facts struct {
	Project *string `json:"project"`
	// LocalMinutes is the local time as minutes from midnight. The caller
	// injects it because this package neither reads the clock nor knows the
	// time zone.
	LocalMinutes *uint16 `json:"local_minutes"`
	HasImage     *bool   `json:"has_image"`
	Context      *string `json:"context"`
	// TouchedPath is the path this request touches, relative or absolute.
	TouchedPath  *string `json:"touched_path"`
	ContextTurns *uint32 `json:"context_turns"`
}

// Rule is one routing rule. Every condition must hold (AND) for the rule to
// match.
type Rule struct {
	Name       string      `json:"name"`
	Conditions []Condition `json:"conditions"`
	Target     string      `json:"target"`
}

// Matches reports whether every condition of the rule holds. A rule without
// conditions always matches: that is what a catch-all rule is.
func (r Rule) Matches(facts Facts) bool {
	for _, condition := range r.Conditions {
		if !condition.matches(facts) {
			return false
		}
	}
	return true
}

func (c Condition) matches(facts Facts) bool {
	switch c.Kind {
	case ConditionProject:
		return facts.Project != nil && *facts.Project == c.Value
	case ConditionLocalTime:
		if facts.LocalMinutes == nil {
			return false
		}
		minutes := *facts.LocalMinutes
		if c.StartMinutes <= c.EndMinutes {
			return minutes >= c.StartMinutes && minutes < c.EndMinutes
		}
		// Across midnight: 22:00-02:00 covers [start, 1440) union [0, end).
		return minutes >= c.StartMinutes || minutes < c.EndMinutes
	case ConditionHasImage:
		return facts.HasImage != nil && *facts.HasImage == c.Expected
	case ConditionContextMentions:
		if facts.Context == nil {
			return false
		}
		return strings.Contains(strings.ToLower(*facts.Context), strings.ToLower(c.Value))
	case ConditionPathWithin:
		if facts.TouchedPath == nil {
			return false
		}
		return PathWithin(c.Root, *facts.TouchedPath)
	case ConditionContextDepth:
		return facts.ContextTurns != nil && *facts.ContextTurns >= c.MinTurns
	}
	return false
}

// PathWithin reports whether a path sits inside a root directory.
//
// The comparison is per path segment, not a string prefix: "/work/app-evil"
// starts with "/work/app" but is not inside it. A path containing ".." is
// never inside a root, because normalisation rules differ between
// implementations.
func PathWithin(root, path string) bool {
	rootParts := splitSegments(strings.TrimRight(root, "/"))
	pathParts := splitSegments(path)
	for _, part := range pathParts {
		if part == ".." {
			return false
		}
	}
	if len(rootParts) == 0 {
		return false
	}
	if len(pathParts) < len(rootParts) {
		return false
	}
	for index, part := range rootParts {
		if part != pathParts[index] {
			return false
		}
	}
	return true
}

func splitSegments(value string) []string {
	segments := make([]string, 0, 8)
	for _, part := range strings.Split(value, "/") {
		if part != "" {
			segments = append(segments, part)
		}
	}
	return segments
}

// IntentKind is the state of an intent lookup.
type IntentKind string

// The intent kinds.
const (
	IntentResolved    IntentKind = "resolved"
	IntentUnavailable IntentKind = "unavailable"
	IntentNoMatch     IntentKind = "no_match"
)

// Intent is the routing hint a model may have produced. Unavailable covers
// both a timeout and an error: for routing they mean the same thing.
type Intent struct {
	Kind   IntentKind `json:"kind"`
	Target string     `json:"target"`
}

// RoutingMode selects between degrading to the condition rules or refusing.
type RoutingMode string

// The routing modes.
const (
	// RoutingNormal prefers the intent and falls back to the condition rules
	// when the intent is unavailable or has no match.
	RoutingNormal RoutingMode = "normal"
	// RoutingStrict must follow the intent. A failed or unmatched intent
	// reports unrouted instead of falling back.
	RoutingStrict RoutingMode = "strict"
)

// RouteSelection is the outcome of a routing decision.
type RouteSelection struct {
	Target string `json:"target"`
	// Source records where the target came from: "intent", "rule:<name>" or
	// "sticky".
	Source   string `json:"source"`
	Unrouted bool   `json:"unrouted"`
}

// Sticky keeps the target across calls inside one round.
type Sticky struct {
	Round  uint64  `json:"round"`
	Target *string `json:"target"`
	Source *string `json:"source"`
}

// Route decides a target with the normal mode.
func Route(rules []Rule, facts Facts, intent Intent, round uint64, sticky *Sticky) RouteSelection {
	return RouteWithMode(rules, facts, intent, round, sticky, RoutingNormal)
}

// RouteWithMode decides a target.
//
// The first matching rule wins in declaration order: the declaration order
// is the only thing the author fully controls. A rule whose condition cannot
// be read does not match, and the search continues with the next rule.
//
// A target chosen inside one round is kept for the rest of that round, so
// both halves of one conversation go through the same door and the billing
// and the audit trail still line up.
func RouteWithMode(
	rules []Rule,
	facts Facts,
	intent Intent,
	round uint64,
	sticky *Sticky,
	mode RoutingMode,
) RouteSelection {
	if sticky.Round == round && sticky.Target != nil {
		source := "sticky"
		if sticky.Source != nil {
			source = *sticky.Source
		}
		return RouteSelection{Target: *sticky.Target, Source: source}
	}

	target, source := "", ""
	switch intent.Kind {
	case IntentResolved:
		target, source = intent.Target, "intent"
	default:
		if mode == RoutingStrict {
			sticky.Round = round
			sticky.Target = nil
			sticky.Source = nil
			return RouteSelection{Unrouted: true}
		}
		matched := false
		for _, rule := range rules {
			if !rule.Matches(facts) {
				continue
			}
			target, source = rule.Target, "rule:"+rule.Name
			matched = true
			break
		}
		if !matched {
			sticky.Round = round
			sticky.Target = nil
			sticky.Source = nil
			return RouteSelection{Unrouted: true}
		}
	}

	sticky.Round = round
	chosen, chosenSource := target, source
	sticky.Target = &chosen
	sticky.Source = &chosenSource
	return RouteSelection{Target: target, Source: source}
}

// IntentCacheTTLMS is how long an intent stays cached.
const IntentCacheTTLMS int64 = 10 * 60 * 1000

// IntentCacheCap is the maximum number of cached intents.
const IntentCacheCap = 1000

// CachedIntent is one cached intent.
type CachedIntent struct {
	Target     string `json:"target"`
	CachedAtMS int64  `json:"cached_at_ms"`
}

// IntentCache keeps intents so the same prompt does not need another model
// call for classification.
type IntentCache struct {
	entries map[string]CachedIntent
}

// NewIntentCache returns an empty cache.
func NewIntentCache() *IntentCache {
	return &IntentCache{entries: make(map[string]CachedIntent)}
}

// Get returns a cached intent. An entry past its time to live is dropped.
func (c *IntentCache) Get(prompt string, nowMS int64) (string, bool) {
	key := strings.TrimSpace(prompt)
	entry, ok := c.entries[key]
	if !ok {
		return "", false
	}
	if nowMS-entry.CachedAtMS <= IntentCacheTTLMS {
		return entry.Target, true
	}
	delete(c.entries, key)
	return "", false
}

// Put stores an intent. When the cache is full the oldest entry is dropped.
//
// The victim is the entry with the smallest timestamp; entries sharing a
// timestamp are broken by key so the eviction stays deterministic.
func (c *IntentCache) Put(prompt, target string, nowMS int64) {
	if c.entries == nil {
		c.entries = make(map[string]CachedIntent)
	}
	key := strings.TrimSpace(prompt)
	if len(c.entries) >= IntentCacheCap {
		oldestKey := ""
		oldest := int64(0)
		for candidateKey, entry := range c.entries {
			if oldestKey == "" || entry.CachedAtMS < oldest ||
				(entry.CachedAtMS == oldest && candidateKey < oldestKey) {
				oldestKey, oldest = candidateKey, entry.CachedAtMS
			}
		}
		if oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.entries[key] = CachedIntent{Target: target, CachedAtMS: nowMS}
}

// Len returns the number of cached intents.
func (c *IntentCache) Len() int {
	return len(c.entries)
}

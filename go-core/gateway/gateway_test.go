package gateway

import "testing"

// The fixture based parity tests in this package check that Go agrees with
// the Rust implementation. The tests below state the same rules directly, so
// the contract stays readable on its own once the Rust side is archived.

func TestUnknownUsageNeverCountsAsZero(t *testing.T) {
	unknown := Candidate{Name: "a"}
	known := Candidate{Name: "b", Usage: uint64Ptr(9_000_000)}
	for _, strategy := range []Strategy{StrategyUsage, StrategySmart} {
		selection := strategy.Select([]Candidate{unknown, known}, 0)
		if selection.Index != 1 {
			t.Fatalf("%s: got index %d, want 1 — an unknown reading must not win as zero",
				strategy, selection.Index)
		}
	}
	// Every reading unknown falls back to declaration order without claiming
	// anything about usage.
	selection := StrategyUsage.Select([]Candidate{{Name: "x"}, {Name: "y"}}, 0)
	if selection.Index != 0 {
		t.Fatalf("usage: got index %d, want 0", selection.Index)
	}
}

func TestAllPausedIsExhaustedNotAnError(t *testing.T) {
	paused := []Candidate{{Name: "a", Paused: true}, {Name: "b", Paused: true}}
	selection := StrategyOrder.Select(paused, 0)
	if !selection.Exhausted {
		t.Fatal("every candidate paused must report exhausted, not a pick")
	}
	one := []Candidate{{Name: "a", Paused: true}, {Name: "b"}}
	if selection := StrategyOrder.Select(one, 0); selection.Index != 1 {
		t.Fatalf("paused candidate must be skipped, got index %d", selection.Index)
	}
}

func TestStrategiesAreDeterministic(t *testing.T) {
	candidates := []Candidate{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	for _, strategy := range AllStrategies() {
		first := strategy.Select(candidates, 3)
		for attempt := 0; attempt < 5; attempt++ {
			again := strategy.Select(candidates, 3)
			if again != first {
				t.Fatalf("%s: same state must give the same candidate, got %+v then %+v",
					strategy, first, again)
			}
		}
	}
}

func TestGroupWithACycleIsRefused(t *testing.T) {
	edges := func(name string) []string {
		switch name {
		case "a":
			return []string{"b"}
		case "b":
			return []string{"a"}
		}
		return nil
	}
	err := ValidateGroup("a", edges, MaxGroupDepth)
	if err == nil || err.Error() != GroupCycle {
		t.Fatalf("got %v, want a cycle refusal", err)
	}
}

func TestDeepGroupIsRefusedAtLoadTime(t *testing.T) {
	edges := func(name string) []string {
		index := 0
		for _, char := range name {
			index = index*10 + int(char-'0')
		}
		if index < 9 {
			return []string{string(rune('0' + index + 1))}
		}
		return nil
	}
	err := ValidateGroup("0", edges, MaxGroupDepth)
	if err == nil || err.Error() != GroupDepthExceeded {
		t.Fatalf("got %v, want a depth refusal", err)
	}
}

func TestPathBoundaryIsPerSegmentNotPrefix(t *testing.T) {
	if !PathWithin("/work/app", "/work/app/src/main.rs") {
		t.Fatal("a path inside the root must be accepted")
	}
	if PathWithin("/work/app", "/work/app-evil/src/main.rs") {
		t.Fatal("a shared string prefix is not the same directory")
	}
	if PathWithin("/work/app", "/work/app/../etc/passwd") {
		t.Fatal("a relative segment must never be accepted")
	}
}

func TestThrottlingIsNotAutoRetriedNorFallenBack(t *testing.T) {
	throttled := EligibilityThrottled
	if throttled.AutoRetryable() {
		t.Fatal("throttling states when to come back, so it is not auto retried")
	}
	if ShouldFallback(throttled) {
		t.Fatal("falling back onto another node only hits the same wall")
	}
	if !ShouldFallback(EligibilityTransient) {
		t.Fatal("a transient failure is worth trying another candidate")
	}
}

func TestCredentialAndRequestFailuresAreToldApart(t *testing.T) {
	credential := Classify(Failure{Kind: FailureAuthFailed})
	request := Classify(Failure{Kind: FailureHttpStatus, Status: 404})
	configuration := Classify(Failure{Kind: FailureInvalidAddress})
	if credential != EligibilityCredential {
		t.Fatalf("auth failure: got %q, want credential", credential)
	}
	if request != EligibilityRequest {
		t.Fatalf("not found: got %q, want request", request)
	}
	if configuration != EligibilityConfiguration {
		t.Fatalf("bad address: got %q, want configuration", configuration)
	}
	for _, eligibility := range []Eligibility{credential, request, configuration} {
		if ShouldFallback(eligibility) {
			t.Fatalf("%q must not fall back — another node changes nothing", eligibility)
		}
	}
}

func TestRetryBudgetIsBounded(t *testing.T) {
	if !Budget(EligibilityTransient, 0) || !Budget(EligibilityTransient, 1) {
		t.Fatal("a transient failure may be retried up to the bound")
	}
	if Budget(EligibilityTransient, MaxRetriesPerCandidate) {
		t.Fatal("the retry budget must stop")
	}
	if Budget(EligibilityRequest, 0) {
		t.Fatal("a request failure must not be retried")
	}
}

func TestFallbackChainIsWalkedInDeclarationOrder(t *testing.T) {
	chain := []string{"primary", "secondary", "tertiary"}
	if err := ValidateChain(chain); err != nil {
		t.Fatalf("a valid chain was refused: %v", err)
	}
	first, ok := FirstCandidate(chain)
	if !ok || first != "primary" {
		t.Fatalf("first: got %q (%v)", first, ok)
	}
	next, ok := NextCandidate(chain, "primary")
	if !ok || next != "secondary" {
		t.Fatalf("next: got %q (%v)", next, ok)
	}
	if _, ok := NextCandidate(chain, "tertiary"); ok {
		t.Fatal("the end of the chain is not an error but must report no candidate")
	}
	if _, ok := NextCandidate(chain, "unknown"); ok {
		t.Fatal("a candidate outside the chain has no successor")
	}
}

func TestDuplicateAndOverLongChainsAreRefused(t *testing.T) {
	if err := ValidateChain([]string{"a", "b", "a"}); err == nil ||
		err.Error() != string(FallbackDuplicateCandidate) {
		t.Fatalf("duplicate candidate: got %v", err)
	}
	if err := ValidateChain(nil); err == nil ||
		err.Error() != string(FallbackEmptyChain) {
		t.Fatalf("empty chain: got %v", err)
	}
	tooLong := make([]string, 0, MaxFallbackChain+1)
	for index := 0; index <= MaxFallbackChain; index++ {
		tooLong = append(tooLong, string(rune('a'+index)))
	}
	if err := ValidateChain(tooLong); err == nil ||
		err.Error() != string(FallbackChainTooLong) {
		t.Fatalf("over long chain: got %v", err)
	}
}

func TestFirstMatchingRuleWinsInDeclarationOrder(t *testing.T) {
	rules := []Rule{
		{Name: "图片", Conditions: []Condition{{Kind: ConditionHasImage, Expected: true}}, Target: "vision"},
		{Name: "项目", Conditions: []Condition{{Kind: ConditionProject, Value: "web"}}, Target: "web-target"},
		{Name: "兜底", Target: "fallback"},
	}
	project := "web"
	facts := Facts{Project: &project}
	selection := Route(rules, facts, Intent{Kind: IntentUnavailable}, 1, &Sticky{})
	if selection.Target != "web-target" || selection.Source != "rule:项目" {
		t.Fatalf("got %+v, want the project rule", selection)
	}
}

func TestUnreadableFactNeverMatches(t *testing.T) {
	rules := []Rule{
		{Name: "项目", Conditions: []Condition{{Kind: ConditionProject, Value: "web"}}, Target: "web-target"},
	}
	selection := Route(rules, Facts{}, Intent{Kind: IntentUnavailable}, 1, &Sticky{})
	if !selection.Unrouted {
		t.Fatalf("an unreadable fact must not satisfy a rule, got %+v", selection)
	}
}

func TestStrictModeRefusesInsteadOfFallingBack(t *testing.T) {
	rules := []Rule{{Name: "兜底", Target: "fallback"}}
	facts := Facts{}
	selection := RouteWithMode(rules, facts, Intent{Kind: IntentUnavailable}, 1,
		&Sticky{}, RoutingStrict)
	if !selection.Unrouted {
		t.Fatalf("strict mode must not fall back to the condition rules, got %+v", selection)
	}
}

func TestTargetStaysInsideOneRound(t *testing.T) {
	rules := []Rule{{Name: "兜底", Target: "fallback"}}
	sticky := &Sticky{}
	first := Route(rules, Facts{}, Intent{Kind: IntentResolved, Target: "chosen"}, 1, sticky)
	if first.Target != "chosen" {
		t.Fatalf("got %+v", first)
	}
	second := Route(rules, Facts{}, Intent{Kind: IntentResolved, Target: "other"}, 1, sticky)
	if second.Target != "chosen" {
		t.Fatalf("inside one round the target must stay, got %+v", second)
	}
	third := Route(rules, Facts{}, Intent{Kind: IntentResolved, Target: "other"}, 2, sticky)
	if third.Target != "other" {
		t.Fatalf("a new round may choose again, got %+v", third)
	}
}

func TestIntentCacheExpires(t *testing.T) {
	cache := NewIntentCache()
	cache.Put("prompt", "target", 1_000)
	if target, hit := cache.Get("prompt", 1_000); !hit || target != "target" {
		t.Fatalf("got %q (%v)", target, hit)
	}
	if _, hit := cache.Get("prompt", 1_000+IntentCacheTTLMS+1); hit {
		t.Fatal("an expired intent must not be served")
	}
	if cache.Len() != 0 {
		t.Fatal("an expired entry must be dropped")
	}
}

func TestUnknownSupportIsNotUsable(t *testing.T) {
	if SupportUnknown.Usable() {
		t.Fatal("an unverified capability is not usable")
	}
	if Lookup(ProtocolGemini, CapabilityReasoning) != SupportUnknown {
		t.Fatal("the gemini reasoning cell is unknown, not unsupported")
	}
	if Lookup(ProtocolChat, CapabilityReasoning) != SupportUnsupported {
		t.Fatal("the chat reasoning cell is unsupported")
	}
	// A combination outside the four-protocol/five-capability grid also answers
	// unknown. Matrix() never reaches this branch — it only asks the declared
	// cells — so the fallthrough had no assertion at all: turning it into
	// unsupported kept the whole package green. The difference matters because
	// unknown and unsupported are different answers to a caller deciding whether
	// to route at all: unsupported says "we tried"; unknown says "never verified".
	for _, name := range []Protocol{"grpc", "", "Chat"} {
		if got := Lookup(name, CapabilityStreaming); got != SupportUnknown {
			t.Fatalf("unknown protocol %q must stay unknown, got %s", name, got)
		}
	}
	for _, name := range []Capability{"audio", "", "Streaming"} {
		if got := Lookup(ProtocolChat, name); got != SupportUnknown {
			t.Fatalf("unknown capability %q must stay unknown, got %s", name, got)
		}
	}
}

func uint64Ptr(value uint64) *uint64 {
	return &value
}

// TestFirstMatchingRuleWins pins the requirement's 首规则 literally. The case
// beside it uses a single rule, so it proves a matching rule wins over an
// alias — not that the *first* of several matching rules wins. Two rules with
// identical conditions, different targets, and the mirror image in the
// opposite order: only a resolver that reads declaration order can satisfy
// both halves.
func TestFirstMatchingRuleWins(t *testing.T) {
	image := true
	context := "hello"
	facts := Facts{HasImage: &image, Context: &context}
	if !(Rule{Name: "x", Conditions: []Condition{{Kind: ConditionHasImage, Expected: true}}}).Matches(facts) {
		t.Fatal("the fixture facts must satisfy the condition, or nothing below is tested")
	}
	first := Route([]Rule{
		{Name: "first", Conditions: []Condition{{Kind: ConditionHasImage, Expected: true}}, Target: "a"},
		{Name: "second", Conditions: []Condition{{Kind: ConditionHasImage, Expected: true}}, Target: "b"},
	}, facts, Intent{Kind: IntentUnavailable}, 1, &Sticky{})
	if first.Target != "a" || first.Source != "rule:first" {
		t.Fatalf("the declared-first matching rule must win: %+v", first)
	}
	reversed := Route([]Rule{
		{Name: "second", Conditions: []Condition{{Kind: ConditionHasImage, Expected: true}}, Target: "b"},
		{Name: "first", Conditions: []Condition{{Kind: ConditionHasImage, Expected: true}}, Target: "a"},
	}, facts, Intent{Kind: IntentUnavailable}, 1, &Sticky{})
	if reversed.Target != "b" || reversed.Source != "rule:second" {
		t.Fatalf("the answer must follow the declaration order, not a fixed preference: %+v", reversed)
	}
}

package gateway

import "testing"

// TestTokenAllowsAndRefuses pins the four limits and the order they are
// reported in: the operator fixes expiry first, then money, then scope.
func TestTokenAllowsAndRefuses(t *testing.T) {
	now := int64(1_700_000_000_000)
	base := TokenPolicy{ID: "t", AllowModels: []string{"m"}, ExpiresAtMS: now + 1000, Budget: 100, Used: 10}
	if err := base.Allows("m", "127.0.0.1", now); err != nil {
		t.Fatalf("a valid request must pass: %v", err)
	}

	cases := []struct {
		name   string
		tweak  func(*TokenPolicy)
		model  string
		addr   string
		nowMS  int64
		expect string
	}{
		{"expired", func(p *TokenPolicy) {}, "m", "127.0.0.1", now + 1000, TokenExpired},
		{"expired and budget reached", func(p *TokenPolicy) { p.Used = 100 }, "m", "127.0.0.1", now + 1000, TokenExpired},
		{"budget reached", func(p *TokenPolicy) { p.Used = 100 }, "m", "127.0.0.1", now, TokenBudgetExceeded},
		{"budget exceeded", func(p *TokenPolicy) { p.Used = 200 }, "m", "127.0.0.1", now, TokenBudgetExceeded},
		{"model denied", func(p *TokenPolicy) {}, "other", "127.0.0.1", now, TokenModelDenied},
		{"address denied", func(p *TokenPolicy) { p.AllowIPs = []string{"10.0.0."} }, "m", "192.168.1.5:5000", now, TokenAddressDenied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := base
			tc.tweak(&policy)
			err := policy.Allows(tc.model, tc.addr, tc.nowMS)
			refusal, ok := TokenRefusalOf(err)
			if !ok || refusal.Code != tc.expect {
				t.Fatalf("want %q, got %v", tc.expect, err)
			}
		})
	}
}

// TestUndeclaredBudgetIsNotZero is the trap this pins: a token with no budget
// declared must not read as "spent everything". The same applies to an empty
// allow-list, which means "not declared", not "deny all".
func TestUndeclaredBudgetIsNotZero(t *testing.T) {
	policy := TokenPolicy{ID: "t", Used: 5_000}
	if err := policy.Allows("any-model", "127.0.0.1", 1); err != nil {
		t.Fatalf("an undeclared budget must not refuse: %v", err)
	}
	if _, declared := policy.Remaining(); declared {
		t.Fatal("an undeclared budget has no remaining amount")
	}
	declared := TokenPolicy{ID: "t", Budget: 100, Used: 40}
	if remaining, ok := declared.Remaining(); !ok || remaining != 60 {
		t.Fatalf("remaining: %d %v", remaining, ok)
	}
	spent := TokenPolicy{ID: "t", Budget: 100, Used: 100}
	if remaining, ok := spent.Remaining(); !ok || remaining != 0 {
		t.Fatalf("a spent budget has nothing left: %d %v", remaining, ok)
	}
}

// TestAddressPrefixDoesNotMatchNeighbours pins the string-prefix trap: a
// declared "10.0.0.1" must not admit "10.0.0.10".
func TestAddressPrefixDoesNotMatchNeighbours(t *testing.T) {
	exact := TokenPolicy{ID: "t", AllowIPs: []string{"10.0.0.1"}}
	if err := exact.Allows("m", "10.0.0.10:1234", 1); err == nil {
		t.Fatal("an exact entry must not admit a neighbour")
	}
	if err := exact.Allows("m", "10.0.0.1:1234", 1); err != nil {
		t.Fatalf("the exact entry must admit itself: %v", err)
	}
	rangeEntry := TokenPolicy{ID: "t", AllowIPs: []string{"10.0.0."}}
	if err := rangeEntry.Allows("m", "10.0.0.42:1", 1); err != nil {
		t.Fatalf("a declared prefix admits its range: %v", err)
	}
	// The range marker is the trailing dot, and only that. A writer who forgot
	// it must get an exact entry, not a prefix that admits 10.0.0.42 as well:
	// dropping the dot check would silently widen every exact entry.
	noMarker := TokenPolicy{ID: "t", AllowIPs: []string{"10.0.0"}}
	if err := noMarker.Allows("m", "10.0.0.42:1", 1); err == nil {
		t.Fatal("an entry without the range marker must not admit its neighbours")
	}
	if err := noMarker.Allows("m", "10.0.0:1", 1); err != nil {
		t.Fatalf("an exact entry admits itself: %v", err)
	}
}

// TestParseExpiryAcceptsOnlyStatedForms keeps an unreadable expiry from being
// guessed at.
func TestParseExpiryAcceptsOnlyStatedForms(t *testing.T) {
	if ms, err := ParseExpiry(""); err != nil || ms != 0 {
		t.Fatalf("empty means no expiry: %d %v", ms, err)
	}
	if ms, err := ParseExpiry("2026-11-30"); err != nil || ms == 0 {
		t.Fatalf("a date must parse: %d %v", ms, err)
	}
	if _, err := ParseExpiry("next tuesday"); err == nil {
		t.Fatal("an unreadable expiry must be refused")
	}
}

// TestWildcardModelListAdmitsAnyModel pins the one shape every configured token
// uses. The neighbouring cases all declare concrete model names, and the server
// fixtures pass "*" incidentally — a resolver that dropped the wildcard branch
// would still satisfy all of them, because those requests name a model the list
// would have to match literally. Deleting the branch left the whole package
// green, which is what this case exists to prevent.
func TestWildcardModelListAdmitsAnyModel(t *testing.T) {
	policy := TokenPolicy{ID: "t", AllowModels: []string{"*"}}
	for _, model := range []string{"claude-sonnet-4", "gpt-5", "gemini-2.5-pro", "本地模型"} {
		if err := policy.Allows(model, "127.0.0.1", 1); err != nil {
			t.Fatalf("a wildcard list must admit %q: %v", model, err)
		}
	}
	// The wildcard is not a catch-all for an empty list: a list that names only
	// concrete models still refuses an unlisted one.
	strict := TokenPolicy{ID: "t", AllowModels: []string{"claude-sonnet-4"}}
	if err := strict.Allows("gpt-5", "127.0.0.1", 1); err == nil {
		t.Fatal("a listed-only model must not be admitted by a concrete list")
	}
}

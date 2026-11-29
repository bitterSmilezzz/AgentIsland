package gateway

import "testing"

func mustResolver(t *testing.T, aliases []Alias, rules []Rule, models []string) *Resolver {
	t.Helper()
	r, err := NewResolver(aliases, rules, models)
	if err != nil {
		t.Fatalf("resolver: %v", err)
	}
	return r
}

// TestResolveOrder pins the precedence: a matching rule first, then an alias,
// then the name itself. Declaration order decides among rules, so the operator
// controls it.
func TestResolveOrder(t *testing.T) {
	models := []string{"vision", "chat-model"}
	aliases := []Alias{{Name: "fast", Model: "chat-model"}, {Name: "smart", Model: "chat-model"}}
	withImage := []Rule{{Name: "image", Conditions: []Condition{{Kind: ConditionHasImage, Expected: true}}, Target: "vision"}}
	r := mustResolver(t, aliases, withImage, models)

	image := true
	text := "hello"
	imageFacts := Facts{HasImage: &image, Context: &text}
	if got := r.Resolve("fast", imageFacts); got.Model != "vision" || got.Source != "rule:image" {
		t.Fatalf("a matching rule must win: %+v", got)
	}
	noImage := false
	plainFacts := Facts{HasImage: &noImage, Context: &text}
	if got := r.Resolve("fast", plainFacts); got.Model != "chat-model" || got.Source != "alias:fast" {
		t.Fatalf("an alias must win over the literal name: %+v", got)
	}
	if got := r.Resolve("chat-model", plainFacts); got.Model != "chat-model" || got.Source != "direct" {
		t.Fatalf("a declared model resolves to itself: %+v", got)
	}
	if got := r.Resolve("unknown", plainFacts); !got.Unrouted {
		t.Fatalf("an undeclared name is unrouted: %+v", got)
	}
}

// TestResolverSkipsRulesWithUnknownFacts is the boundary the Facts type documents: a
// fact the gateway cannot read must not satisfy a condition. A rule that needs
// the project must stay inert on a surface with no project information.
func TestResolverSkipsRulesWithUnknownFacts(t *testing.T) {
	rules := []Rule{{Name: "by-project", Conditions: []Condition{{Kind: ConditionProject, Value: "x"}}, Target: "a"}}
	r := mustResolver(t, nil, rules, []string{"a", "b"})
	if got := r.Resolve("b", Facts{}); got.Model != "b" || got.Source != "direct" {
		t.Fatalf("an unknown fact must not match: %+v", got)
	}
	project := "x"
	if got := r.Resolve("b", Facts{Project: &project}); got.Model != "a" || got.Source != "rule:by-project" {
		t.Fatalf("a known fact must match: %+v", got)
	}
}

// TestResolverRefusals pins each load-time refusal: every one of these would
// otherwise fail on the first request that happens to hit it.
func TestResolverRefusals(t *testing.T) {
	cases := []struct {
		name    string
		aliases []Alias
		rules   []Rule
		code    string
	}{
		{"duplicate alias", []Alias{{Name: "a", Model: "m"}, {Name: "a", Model: "m"}}, nil, ResolverDuplicateAlias},
		{"empty alias", []Alias{{Name: "", Model: "m"}}, nil, ResolverEmptyAlias},
		{"alias shadows a model", []Alias{{Name: "m", Model: "m"}}, nil, ResolverAliasShadows},
		{"alias cycle", []Alias{{Name: "a", Model: "b"}, {Name: "b", Model: "a"}}, nil, ResolverAliasCycle},
		{"alias points nowhere", []Alias{{Name: "a", Model: "nope"}}, nil, ResolverUnknownAlias},
		{"rule without target", nil, []Rule{{Name: "r"}}, ResolverRuleNoTarget},
		{"rule target unknown", nil, []Rule{{Name: "r", Target: "nope"}}, ResolverRuleTargetGone},
		{"duplicate rule", nil, []Rule{{Name: "r", Target: "m"}, {Name: "r", Target: "m"}}, ResolverDuplicateRule},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewResolver(tc.aliases, tc.rules, []string{"m"})
			if err == nil {
				t.Fatal("the resolver must refuse this configuration")
			}
			refusal, ok := err.(*ResolverRefusal)
			if !ok || refusal.Code != tc.code {
				t.Fatalf("want %q, got %v", tc.code, err)
			}
		})
	}
}

// TestAliasChainResolves pins that a chain resolves to its end, and that the
// depth bound is a refusal rather than a walk.
func TestAliasChainResolves(t *testing.T) {
	r := mustResolver(t, []Alias{{Name: "a", Model: "b"}, {Name: "b", Model: "m"}}, nil, []string{"m"})
	if got := r.Resolve("a", Facts{}); got.Model != "m" || got.Source != "alias:a" {
		t.Fatalf("a chain resolves to its end: %+v", got)
	}
	// A chain longer than the bound is refused at load time.
	long := make([]Alias, 0, MaxAliasDepth+2)
	for i := 0; i < MaxAliasDepth+2; i++ {
		long = append(long, Alias{Name: "a" + string(rune('a'+i)), Model: "a" + string(rune('a'+i+1))})
	}
	long = append(long, Alias{Name: "a" + string(rune('a'+MaxAliasDepth+2)), Model: "m"})
	if _, err := NewResolver(long, nil, []string{"m"}); err == nil {
		t.Fatal("a chain past the bound must be refused")
	}
}

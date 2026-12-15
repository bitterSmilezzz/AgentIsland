package deeplink

import (
	"strings"
	"testing"
)

func TestSimpleActionsParseWithoutAnythingElse(t *testing.T) {
	for verb, kind := range map[string]ActionKind{
		"toggle": ActionToggle, "expand": ActionExpand, "collapse": ActionCollapse,
		"analytics": ActionAnalytics, "toolbox": ActionToolbox, "workbench": ActionWorkbench,
		"workbench-hide": ActionWorkbenchHide, "clean": ActionClean, "export": ActionExport,
	} {
		action, ok := Parse("agentisland://" + verb)
		if !ok || action.Kind != kind {
			t.Errorf("Parse(%q) = %+v, %v; want %q", verb, action, ok, kind)
		}
	}
	if (Action{Kind: ActionWorkbenchHide}).RevealsWindow() {
		t.Fatal("workbench-hide must not reveal a window")
	}
	// Tolerate a doubled slash.
	if a, ok := Parse("agentisland:///toggle"); !ok || a.Kind != ActionToggle {
		t.Fatalf("agentisland:///toggle = %+v %v", a, ok)
	}
}

func TestSchemeCaseInsensitiveButRestIsNot(t *testing.T) {
	if a, ok := Parse("AGENTISLAND://toggle"); !ok || a.Kind != ActionToggle {
		t.Fatal("the scheme must be case insensitive")
	}
	if a, ok := Parse("agentisland://Agent?id=claude"); !ok || a.Kind != ActionAgent || a.AgentID != "claude" {
		t.Fatalf("host is case insensitive, id must be kept: %+v %v", a, ok)
	}
	if _, ok := Parse("agentisland://agent?id=Claude"); !ok {
		t.Fatal("id case must be preserved")
	}
	if a, ok := Parse("agentisland://agent?id=Claude"); !ok || a.AgentID != "Claude" {
		t.Fatalf("id must not be lowercased: %+v", a)
	}
}

func TestAgentDeepLinkNeedsAnID(t *testing.T) {
	if a, ok := Parse("agentisland://agent?id=claude"); !ok || a.AgentID != "claude" {
		t.Fatalf("%+v %v", a, ok)
	}
	for _, url := range []string{"agentisland://agent", "agentisland://agent?id=", "agentisland://agent?id=%20%20"} {
		if _, ok := Parse(url); ok {
			t.Fatalf("%q without a real id must not parse", url)
		}
	}
}

func TestUnknownVerbIsRefusedRatherThanGuessed(t *testing.T) {
	for _, url := range []string{
		"agentisland://toggles", "agentisland://", "", "https://example.com/toggle",
		"agentisland://settingsx", "agentisland://agentx?id=1",
	} {
		if _, ok := Parse(url); ok {
			t.Fatalf("unknown URL %q must be refused", url)
		}
	}
}

func TestResolveNotifyRequiresAKnownAgent(t *testing.T) {
	known := []string{"codex", "claude"}
	a, ok := Parse("agentisland://notify?agent=codex&type=attention")
	if !ok {
		t.Fatal("parse must succeed")
	}
	target, ok := ResolveNotify(a, known)
	if !ok || target.Agent != "codex" || target.Type != "attention" {
		t.Fatalf("%+v %v", target, ok)
	}
	for _, bad := range []string{
		"agentisland://notify?agent=..%2Fwhatever&type=attention",
		"agentisland://notify?agent=&type=attention",
		"agentisland://notify?type=attention",
	} {
		a, ok := Parse(bad)
		if !ok {
			t.Fatalf("parse-level: %q", bad)
		}
		if _, ok := ResolveNotify(a, known); ok {
			t.Fatalf("notify target %q must be refused", bad)
		}
	}
	// Case-insensitive match resolves to the canonical id.
	a, _ = Parse("agentisland://notify?agent=Claude")
	target, ok = ResolveNotify(a, known)
	if !ok || target.Agent != "claude" {
		t.Fatalf("a case-insensitive id must resolve to the stored id: %+v", target)
	}
	if _, ok := ResolveNotify(Action{Kind: ActionToggle}, known); ok {
		t.Fatal("a non-notify action has no notify target")
	}
}

func TestNotifyDefaultsTypeToAttentionAndKeepsOptionalFields(t *testing.T) {
	a, ok := Parse("agentisland://notify?agent=codex")
	if !ok || a.Type != "attention" {
		t.Fatalf("missing type must default to attention: %+v %v", a, ok)
	}
	if a.Message != "" || a.Detail != "" {
		t.Fatalf("absent optional fields must be empty: %+v", a)
	}
	a, ok = Parse("agentisland://notify?agent=codex&type=failure&message=hi%20there&detail=d")
	if !ok || a.Type != "failure" || a.Message != "hi there" || a.Detail != "d" {
		t.Fatalf("%+v %v", a, ok)
	}
}

func TestQueryValuesArePercentDecoded(t *testing.T) {
	if a, ok := Parse("agentisland://agent?id=a%26b"); !ok || a.AgentID != "a&b" {
		t.Fatalf("%+v %v", a, ok)
	}
	if got := percentDecode("a%20b"); got != "a b" {
		t.Fatalf("%q", got)
	}
	for in, want := range map[string]string{"100%": "100%", "%zz": "%zz", "%2": "%2"} {
		if got := percentDecode(in); got != want {
			t.Fatalf("percentDecode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWhichActionsRevealTheWindow(t *testing.T) {
	if (Action{Kind: ActionSettings, Tab: "general"}).RevealsWindow() {
		t.Fatal("settings is its own window")
	}
	if (Action{Kind: ActionNotify, Agent: "codex", Type: "attention"}).RevealsWindow() {
		t.Fatal("notify must not pull the window up")
	}
	for _, k := range []ActionKind{ActionToggle, ActionExpand, ActionAnalytics, ActionToolbox} {
		if !(Action{Kind: k}).RevealsWindow() {
			t.Errorf("%q must reveal the window", k)
		}
	}
}

func TestSettingsDefaultsTabToGeneral(t *testing.T) {
	if a, ok := Parse("agentisland://settings"); !ok || a.Tab != "general" {
		t.Fatalf("%+v %v", a, ok)
	}
	if a, ok := Parse("agentisland://settings?tab=providers"); !ok || a.Tab != "providers" {
		t.Fatalf("%+v %v", a, ok)
	}
}

func TestSchemeConstant(t *testing.T) {
	if Scheme != "agentisland" {
		t.Fatalf("Scheme = %q", Scheme)
	}
	if !strings.HasPrefix("agentisland://", Scheme+"://") {
		t.Fatal("scheme mismatch")
	}
}

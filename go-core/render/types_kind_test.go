package render

import "testing"

// ResolveKind maps the stored channel name to the renderer's channel. An
// unknown name falls back to ntfy for rendering, but the caller MUST be handed
// the original string back: the UI reports it as "unrecognized" instead of
// letting an edit land under ntfy while the real config keeps the unknown key.
func TestResolveKindKeepsUnknownChannelForTheCaller(t *testing.T) {
	known := []struct {
		raw  string
		want Channel
	}{
		{"ntfy", ChannelNtfy},
		{"feishuBot", ChannelFeishuBot},
		{"wechatPushPlus", ChannelWechatPush},
		{"qqPushPlus", ChannelQqPush},
		{"qqOneBot", ChannelQqOneBot},
		{"customHTTP", ChannelCustomHTTP},
		{"smtpEmail", ChannelSmtpEmail},
	}
	for _, tc := range known {
		raw := tc.raw
		channel, unrecognized := ResolveKind(&raw)
		if channel != tc.want || unrecognized != nil {
			t.Fatalf("ResolveKind(%q) = %q, %v; want %q, nil", tc.raw, channel, unrecognized, tc.want)
		}
	}

	// nil means "never chosen": the default channel, with nothing to report.
	channel, unrecognized := ResolveKind(nil)
	if channel != ChannelNtfy {
		t.Fatalf("ResolveKind(nil) must default to ntfy, got %q", channel)
	}
	// nil means "never chosen", so there is nothing to report back. Callers in
	// this repo dereference the pointer (remote/view.go checks != ""); a non-nil
	// pointer would still change meaning for a caller testing != nil.
	if unrecognized != nil {
		t.Fatalf("ResolveKind(nil) must report no unknown channel at all, got non-nil %v", unrecognized)
	}

	// A name this build does not know renders as ntfy but is reported back
	// verbatim — the caller needs the original to show and to keep.
	unknown := "futureChannel"
	channel, unrecognized = ResolveKind(&unknown)
	if channel != ChannelNtfy {
		t.Fatalf("an unknown channel must render as the default, got %q", channel)
	}
	if unrecognized == nil || *unrecognized != unknown {
		t.Fatalf("the unknown name must be handed back verbatim, got %v", unrecognized)
	}

	// An empty string is not a known channel either: same fallback, reported.
	empty := ""
	channel, unrecognized = ResolveKind(&empty)
	if channel != ChannelNtfy || unrecognized == nil || *unrecognized != "" {
		t.Fatalf("an empty name must be reported as unrecognized: %q, %v", channel, unrecognized)
	}
}

func TestParseChannelAndEventKindAcceptOnlyDeclaredNames(t *testing.T) {
	for _, raw := range []string{"ntfy", "feishuBot", "wechatPushPlus", "qqPushPlus", "qqOneBot", "customHTTP", "smtpEmail"} {
		if channel, ok := ParseChannel(raw); !ok || string(channel) != raw {
			t.Fatalf("ParseChannel(%q) = %q, %v", raw, channel, ok)
		}
	}
	if _, ok := ParseChannel("futureChannel"); ok {
		t.Fatal("an undeclared channel must not parse")
	}

	for _, raw := range []string{"completed", "attention", "costSpike", "question", "failure", "review", "schedule", "chief"} {
		if kind, ok := ParseEventKind(raw); !ok || string(kind) != raw {
			t.Fatalf("ParseEventKind(%q) = %q, %v", raw, kind, ok)
		}
	}
	for _, raw := range []string{"", "Completed", "cost_spike", "unknown"} {
		if _, ok := ParseEventKind(raw); ok {
			t.Fatalf("ParseEventKind(%q) must not accept an undeclared event", raw)
		}
	}
}

// BuildInputs turns the command arguments into the renderer's input: an
// unknown kind becomes attention (the example), an empty agent name becomes
// AgentIsland, and the exact values otherwise survive. These defaults are what
// the desktop preview shows before anyone types anything.
func TestBuildInputsFallsBackToTheExampleValues(t *testing.T) {
	zero := BuildInputs(PreviewArgs{})
	if zero.Kind != EventAttention || zero.AgentName != "AgentIsland" || zero.AgentID != "AgentIsland" || zero.Seconds != 0 {
		t.Fatalf("zero arguments must produce the documented example: %+v", zero)
	}
	actionDetail, message := "开了 PR", "完成"
	explicit := BuildInputs(PreviewArgs{AgentName: "Qoder", Kind: "completed", Seconds: 12, ActionDetail: &actionDetail, Message: &message})
	if explicit.Kind != EventCompleted || explicit.AgentName != "Qoder" || explicit.Seconds != 12 {
		t.Fatalf("explicit values must survive: %+v", explicit)
	}
	if explicit.ActionDetail == nil || *explicit.ActionDetail != "开了 PR" || explicit.Message == nil || *explicit.Message != "完成" {
		t.Fatalf("detail and message must survive: %+v", explicit)
	}
	if bad := BuildInputs(PreviewArgs{Kind: "not-a-kind"}); bad.Kind != EventAttention {
		t.Fatalf("an unknown kind must fall back to attention, got %q", bad.Kind)
	}
}

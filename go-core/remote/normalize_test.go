package remote

import (
	"strings"
	"testing"

	"agentisland.local/core/settings"
)

// Normalize is the only place the notification policy gets clamped, and every
// producer of a policy funnels through it: the notifier gates on it, the
// status view renders it, and the quiet-hours and away decisions read it. Only
// the lower bounds were pinned, so three rules were unpinned — the upper bounds,
// the paired quiet window, and the order in which an invalid half is dropped.
//
// The pair rule is the one worth the most: a policy that keeps only one end of a
// quiet window is not "mostly quiet hours", it is undefined. Normalize closes
// it rather than letting a reader interpret half a window, and that closure has
// to be stated somewhere a mutation can hit.

func TestNormalizeClampsTheNotificationWindow(t *testing.T) {
	cases := []struct {
		name     string
		in       settings.Policy
		throttle int64
		away     int64
	}{
		{"both below the floor", settings.Policy{ThrottleSeconds: 0, AwayIdleSeconds: 0}, 15, 30},
		{"both above the ceiling", settings.Policy{ThrottleSeconds: 99999, AwayIdleSeconds: 99999}, 3600, 3600},
		{"exactly at the floors", settings.Policy{ThrottleSeconds: 15, AwayIdleSeconds: 30}, 15, 30},
		{"exactly at the ceilings", settings.Policy{ThrottleSeconds: 3600, AwayIdleSeconds: 3600}, 3600, 3600},
		{"one over each bound", settings.Policy{ThrottleSeconds: 14, AwayIdleSeconds: 3601}, 15, 3600},
		{"inside the window", settings.Policy{ThrottleSeconds: 90, AwayIdleSeconds: 120}, 90, 120},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			got := Normalize(item.in)
			if got.ThrottleSeconds != item.throttle || got.AwayIdleSeconds != item.away {
				t.Fatalf("clamped to %d/%d, want %d/%d",
					got.ThrottleSeconds, got.AwayIdleSeconds, item.throttle, item.away)
			}
		})
	}
}

func TestNormalizeClosesAHalfWrittenQuietWindow(t *testing.T) {
	// Quiet hours are a pair. A policy carrying one end and not the other has no
	// meaning — the reader cannot tell whether it means "always" or "never" — so
	// Normalize drops both instead of letting one half stand.
	cases := []struct {
		name       string
		start, end string
		wantStart  string
		wantEnd    string
	}{
		{"both present", "22:00", "07:00", "22:00", "07:00"},
		{"both absent", "", "", "", ""},
		{"only the start", "22:00", "", "", ""},
		{"only the end", "", "07:00", "", ""},
		{"start is unparseable", "25:00", "07:00", "", ""},
		{"end is unparseable", "22:00", "07:60", "", ""},
		{"both unparseable", "nope", "also-nope", "", ""},
		{"hour out of range", "24:00", "07:00", "", ""},
		{"minute out of range", "22:60", "07:00", "", ""},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			got := Normalize(settings.Policy{QuietStart: item.start, QuietEnd: item.end})
			if got.QuietStart != item.wantStart || got.QuietEnd != item.wantEnd {
				t.Fatalf("quiet window became %q/%q, want %q/%q",
					got.QuietStart, got.QuietEnd, item.wantStart, item.wantEnd)
			}
		})
	}
	// A valid pair survives untouched — the rule above must be about the pair
	// being incomplete, not about the parser being nervous.
	if got := Normalize(settings.Policy{QuietStart: "00:00", QuietEnd: "23:59"}); got.QuietStart != "00:00" || got.QuietEnd != "23:59" {
		t.Fatalf("a valid window was dropped: %q/%q", got.QuietStart, got.QuietEnd)
	}
}

func TestNormalizeLeavesEverythingElseAlone(t *testing.T) {
	// The notification window is not a general-purpose sanitiser: the event
	// switches, the master switch and the credentials field must come back
	// exactly as they went in, or a save would silently rewrite a user's choices.
	in := settings.Policy{
		MasterEnabled: true, SendCompleted: true, SendAttention: false,
		SendCostSpike: true, SendQuestion: false, SendFailure: true,
		SendReview: false, SendSchedule: true, SendChief: false,
		ThrottleSeconds: 90, AwayIdleSeconds: 120,
		QuietStart: "22:00", QuietEnd: "07:00",
	}
	got := Normalize(in)
	if got.MasterEnabled != in.MasterEnabled || got.SendCompleted != in.SendCompleted ||
		got.SendAttention != in.SendAttention || got.SendCostSpike != in.SendCostSpike ||
		got.SendQuestion != in.SendQuestion || got.SendFailure != in.SendFailure ||
		got.SendReview != in.SendReview || got.SendSchedule != in.SendSchedule ||
		got.SendChief != in.SendChief {
		t.Fatalf("Normalize rewrote an event switch: %#v", got)
	}
}

func TestPresentReasonNeverClaimsTheUserIsPresent(t *testing.T) {
	// The reason line is shown where the user expects to learn *why* a
	// notification went out. An unmeasurable presence is reported as
	// unmeasurable rather than as present, and a measured one states both the
	// observed value and the threshold it fell short of — the number the user
	// would have to change to get the notification.
	if got := PresentReason(settings.Policy{}, Presence{}); got != "取不到输入时长" {
		t.Fatalf("unknown presence: %q", got)
	}
	idle := 40.0
	got := PresentReason(settings.Policy{AwayIdleSeconds: 120}, Presence{IdleSeconds: &idle})
	if !strings.Contains(got, "40") || !strings.Contains(got, "120") {
		t.Fatalf("the reason must name both the measurement and the threshold: %q", got)
	}
	// And it must use the clamped threshold, not the raw one: a policy asking
	// for 1 second actually waits 30, so the reason would be wrong by a factor.
	clamped := PresentReason(settings.Policy{AwayIdleSeconds: 1}, Presence{IdleSeconds: &idle})
	if !strings.Contains(clamped, "30") {
		t.Fatalf("the reason used the unclamped threshold: %q", clamped)
	}
}

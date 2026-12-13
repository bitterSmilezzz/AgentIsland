package remote

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"agentisland.local/core/render"
	"agentisland.local/core/settings"
)

func testInputs() render.Inputs {
	return render.Inputs{AgentID: "agent-1", AgentName: "Synthetic", Kind: render.EventAttention}
}

func testPolicy() settings.Policy {
	return settings.Policy{MasterEnabled: true, SendAttention: true, ThrottleSeconds: 90, AwayIdleSeconds: 120}
}

func testConfig() settings.ChannelConfig {
	return settings.ChannelConfig{URLTemplate: "https://example.test/send", BodyTemplate: "title={title}&desp={body}"}
}

// TestFailedSendIsNotReportedAsAccepted pins the other end: a send that reached
// no one must not come back as accepted either. A caller that acts on the
// classification would otherwise treat a dead channel as working.
func TestFailedSendIsNotReportedAsAccepted(t *testing.T) {
	failing := newTestNotifier(func(render.Request) outcome { return outcome{text: "无法连接通知服务或读取响应"} }, func(Channel) (string, bool) { return "", false })
	result := failing.DispatchResult(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	if result.Kind != ResultFailed {
		t.Fatalf("a transport failure must stay failed: %q (%s)", result.Kind, result.Text)
	}
	// The permanent case is still a failure, not a decline: nothing was blocked
	// by policy, the platform refused.
	refusing := newTestNotifier(func(render.Request) outcome {
		return outcome{permanent: true, text: "服务端返回 404"}
	}, func(Channel) (string, bool) { return "", false })
	result = refusing.DispatchResult(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	if result.Kind != ResultFailed {
		t.Fatalf("a permanent refusal must stay failed: %q (%s)", result.Kind, result.Text)
	}
}

// TestGatedDeclineIsNeverClassifiedAsAccepted pins the structured answer every
// caller relies on: a decline must not be reported as an accepted delivery,
// even though both carry human text that starts differently.
func TestGatedDeclineIsNeverClassifiedAsAccepted(t *testing.T) {
	notifier := newTestNotifier(func(render.Request) outcome { return outcome{accepted: true} }, func(Channel) (string, bool) { return "", false })
	idle := 10.0
	cases := []struct {
		name     string
		policy   settings.Policy
		presence Presence
		want     ResultKind
	}{
		{"master switch", settings.Policy{SendAttention: true}, Presence{}, ResultGated},
		{"event kind", func() settings.Policy { p := testPolicy(); p.SendAttention = false; return p }(), Presence{}, ResultGated},
		// 00:00–23:59 leaves exactly one minute un-quiet: 23:59. A fixture that
		// reads the wall clock therefore passes or fails depending on when the job
		// starts — the Linux runner hit notifier_test.go:73 "quiet hours: got kind
		// accepted want gated (平台已受理)" at 23:59:31 UTC. The clock is pinned in
		// newTestNotifier for this case; the policy itself is unchanged.
		{"quiet hours", func() settings.Policy {
			p := testPolicy()
			p.QuietStart, p.QuietEnd = "00:00", "23:59"
			return p
		}(), Presence{}, ResultGated},
		{"away only", func() settings.Policy {
			p := testPolicy()
			p.OnlyWhenAway = true
			return p
		}(), Presence{IdleSeconds: &idle}, ResultGated},
	}
	for _, c := range cases {
		result := notifier.DispatchResult(testInputs(), c.policy, CustomHTTP, testConfig(), c.presence)
		if result.Kind != c.want {
			t.Fatalf("%s: got kind %q want %q (%s)", c.name, result.Kind, c.want, result.Text)
		}
	}
	// An unusable channel is its own class: it is not the user's policy saying
	// no, it is a configuration that cannot work.
	result := notifier.DispatchResult(testInputs(), testPolicy(), CustomHTTP, settings.ChannelConfig{}, Presence{})
	if result.Kind != ResultUnconfigured {
		t.Fatalf("missing channel fields: got %q (%s)", result.Kind, result.Text)
	}
	// A real send is the only thing called accepted.
	result = notifier.DispatchResult(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	if result.Kind != ResultAccepted || result.Text != "平台已受理" {
		t.Fatalf("accepted send: %q %q", result.Kind, result.Text)
	}
}

func TestNotifierGatesBeforeNetwork(t *testing.T) {
	calls := 0
	notifier := newTestNotifier(func(render.Request) outcome { calls++; return outcome{accepted: true} }, func(Channel) (string, bool) { return "", false })
	policy := testPolicy()
	policy.MasterEnabled = false
	if got := notifier.Dispatch(testInputs(), policy, CustomHTTP, testConfig(), Presence{}); got != "未发：总开关未开" {
		t.Fatalf("master gate: %q", got)
	}
	policy = testPolicy()
	policy.SendAttention = false
	if got := notifier.Dispatch(testInputs(), policy, CustomHTTP, testConfig(), Presence{}); got != "未发：该类事件已关闭" {
		t.Fatalf("kind gate: %q", got)
	}
	policy = testPolicy()
	policy.QuietStart, policy.QuietEnd = "00:00", "23:59"
	notifier.now = func() time.Time { return time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local) }
	if got := notifier.Dispatch(testInputs(), policy, CustomHTTP, testConfig(), Presence{}); got != "未发：静默时段" {
		t.Fatalf("quiet gate: %q", got)
	}
	policy = testPolicy()
	policy.OnlyWhenAway = true
	idle := 10.0
	if got := notifier.Dispatch(testInputs(), policy, CustomHTTP, testConfig(), Presence{IdleSeconds: &idle}); got != "未发：有人在机器前（距上次输入 10 秒，未达 120 秒）" {
		t.Fatalf("away gate: %q", got)
	}
	if calls != 0 {
		t.Fatalf("gated dispatch hit the network %d times", calls)
	}
	if got := notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, settings.ChannelConfig{}, Presence{}); !strings.HasPrefix(got, "未配置") {
		t.Fatalf("unconfigured channel: %q", got)
	}
}

func TestNotifierAcceptedRecordsAndThrottles(t *testing.T) {
	calls := 0
	notifier := newTestNotifier(func(render.Request) outcome { calls++; return outcome{accepted: true} }, func(Channel) (string, bool) { return "token", true })
	if got := notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{}); got != "平台已受理" {
		t.Fatalf("first send: %q", got)
	}
	if got := notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{}); got != "未发：节流命中" {
		t.Fatalf("second send: %q", got)
	}
	if calls != 1 {
		t.Fatalf("throttle did not prevent a call: %d", calls)
	}
	history := notifier.Recent()
	if len(history) != 2 || history[0].Accepted || !history[1].Accepted || history[1].DeliveryLabel != "已受理，未确认送达" {
		t.Fatalf("history: %+v", history)
	}
}

func TestNotifierUnconfirmedAcceptanceBreaksTheKnownFailureStreak(t *testing.T) {
	result := outcome{text: "connection failure before submission"}
	n := newTestNotifier(func(render.Request) outcome { return result }, func(Channel) (string, bool) { return "", false })
	dispatch := func() Result {
		return n.DispatchResult(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	}
	for i := 1; i < EscalateAfterFailures; i++ {
		dispatch()
	}
	result = outcome{acceptanceUnknown: true, text: "final acknowledgement missing"}
	if got := dispatch(); got.Kind != ResultUnconfirmed || got.Tries != 1 || len(n.Escalations()) != 0 {
		t.Fatalf("unconfirmed acceptance escalated as a definite failure: %+v, escalations: %v", got, n.Escalations())
	}
	result = outcome{text: "connection failure before submission"}
	for i := 1; i < EscalateAfterFailures; i++ {
		dispatch()
	}
	if got := n.Escalations(); len(got) != 0 {
		t.Fatalf("failures separated by an unconfirmed receipt must not form a streak: %v", got)
	}
	dispatch()
	if got := n.Escalations(); len(got) != 1 || got[0] != string(CustomHTTP) {
		t.Fatalf("consecutive definite failures stopped escalating: %v", got)
	}
}

func TestNotifierRetriesTemporaryFailureAndEscalates(t *testing.T) {
	sequence := []outcome{{text: "connection reset"}, {accepted: true}}
	index := 0
	notifier := newTestNotifier(func(render.Request) outcome {
		result := sequence[index]
		if index < len(sequence)-1 {
			index++
		}
		return result
	}, func(Channel) (string, bool) { return "token", true })
	got := notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	if got != "平台已受理（重试 1 次后）" {
		t.Fatalf("retried send: %q", got)
	}
	if notifier.ThrottleKeys() != 1 || len(notifier.Escalations()) != 0 {
		t.Fatal("successful retry must clear escalation state")
	}

	failing := newTestNotifier(func(render.Request) outcome { return outcome{text: "connection reset"} }, func(Channel) (string, bool) { return "token", true })
	for i := 0; i < EscalateAfterFailures; i++ {
		failing.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
		failing.now = func() time.Time { return time.Now().Add(time.Duration(i) * time.Hour) }
	}
	if escalations := failing.Escalations(); len(escalations) != 1 || escalations[0] != "customHTTP" {
		t.Fatalf("escalation: %v", escalations)
	}
	permanent := newTestNotifier(func(render.Request) outcome { return outcome{permanent: true, text: "服务端返回 404"} }, func(Channel) (string, bool) { return "token", true })
	if got := permanent.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{}); got != "失败：服务端返回 404（对端明确拒绝，重试无用）" {
		t.Fatalf("permanent: %q", got)
	}
}

func TestNotifierHistoryIsBounded(t *testing.T) {
	notifier := newTestNotifier(func(render.Request) outcome { return outcome{accepted: true} }, func(Channel) (string, bool) { return "token", true })
	base := time.Now()
	for i := 0; i < HistoryLimit+3; i++ {
		notifier.now = func() time.Time { return base.Add(time.Duration(i) * time.Minute) }
		notifier.Dispatch(render.Inputs{AgentID: fmt.Sprintf("fixture-%d", i), AgentName: "Synthetic", Kind: render.EventAttention}, settings.Policy{MasterEnabled: true, SendAttention: true, ThrottleSeconds: 1}, CustomHTTP, testConfig(), Presence{})
	}
	if got := len(notifier.Recent()); got != HistoryLimit {
		t.Fatalf("history size %d, want %d", got, HistoryLimit)
	}
}

func newTestNotifier(perform func(render.Request) outcome, read func(Channel) (string, bool)) *Notifier {
	notifier := NewNotifier()
	notifier.perform, notifier.secret, notifier.retryDelay = perform, read, 0
	// The quiet-hours gate reads the wall clock. A fixture that inherits
	// time.Now makes "00:00–23:59 is quiet" depend on the runner's time zone and
	// on when the job happens to start: the same suite passed here and failed on
	// the Linux runner for exactly this reason. Pin the clock so a gate case
	// asserts the policy, not the calendar.
	notifier.now = func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) }
	return notifier
}

// The delivered table is what refuses a repeat, so it has to be bounded: it
// lives for the life of the process and one app run can accept thousands of
// events. Two properties, neither asserted before -- dropping the cap and
// evicting the entry being written both kept the package green:
//
//   - the table stops at throttleLimit entries;
//   - eviction removes the OLDEST accepted event, so recently accepted events
//     keep their protection instead of the newest one losing it.
func TestDeliveredTableIsBoundedAndEvictsTheOldest(t *testing.T) {
	var requests []render.Request
	notifier := newTestNotifier(func(request render.Request) outcome {
		requests = append(requests, request)
		return outcome{accepted: true, text: "已受理"}
	}, func(Channel) (string, bool) { return "", false })
	policy := settings.Policy{MasterEnabled: true, SendCompleted: true, ThrottleSeconds: 1}
	base := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	send := func(index int) {
		notifier.now = func() time.Time { return base.Add(time.Duration(index) * time.Minute) }
		notifier.Dispatch(render.Inputs{AgentID: "codex", AgentName: "Codex", Kind: render.EventCompleted,
			EventID: fmt.Sprintf("event-%d", index)}, policy, CustomHTTP, testConfig(), Presence{})
	}
	// probe re-sends an identity under a different agent id, so the throttle
	// table (keyed on agent|kind) cannot be what answers: only the delivered
	// table can. Without that, a probe whose clock moves backwards is refused by
	// the throttle window and proves nothing about the delivered table.
	probe := func(eventID string) bool {
		notifier.now = func() time.Time { return base.Add(time.Duration(throttleLimit+1) * time.Minute) }
		before := len(requests)
		notifier.Dispatch(render.Inputs{AgentID: "codex-probe", AgentName: "Codex", Kind: render.EventCompleted,
			EventID: eventID}, policy, CustomHTTP, testConfig(), Presence{})
		return len(requests) > before
	}
	// One past the cap: the oldest entry is the one pushed out.
	for index := 0; index < throttleLimit+1; index++ {
		send(index)
	}
	notifier.mu.Lock()
	size := len(notifier.delivered)
	_, oldestKept := notifier.delivered["event-0"]
	_, newestKept := notifier.delivered[fmt.Sprintf("event-%d", throttleLimit)]
	notifier.mu.Unlock()
	if size != throttleLimit {
		t.Fatalf("the delivered table must stop at %d entries, got %d", throttleLimit, size)
	}
	if oldestKept {
		t.Fatal("the oldest accepted event is the one that must be evicted")
	}
	if !newestKept {
		t.Fatal("the event just accepted must keep its identity, or the next repeat is sent twice")
	}
	// Both halves have an observable consequence, not just a map shape: the
	// evicted identity may be sent again (it is no longer remembered), while the
	// newest one is still refused.
	if probe(fmt.Sprintf("event-%d", throttleLimit)) {
		t.Fatal("a still-tracked event must not be sent twice")
	}
	if !probe("event-0") {
		t.Fatal("an evicted identity is no longer remembered, so it must be sendable again")
	}
}

func TestSimultaneousNotificationsShareOneSend(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	notifier := newTestNotifier(func(render.Request) outcome {
		close(started)
		<-release
		return outcome{accepted: true}
	}, func(Channel) (string, bool) { return "", false })
	result := make(chan string, 1)
	go func() {
		result <- notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	}()
	<-started
	got := notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	close(release)
	if got != "未发：节流命中" || <-result != "平台已受理" {
		t.Fatalf("simultaneous result: %q", got)
	}
}

func TestManualSendGatesBeforeCredentialsAndSkipsRetry(t *testing.T) {
	reads, sends := 0, 0
	notifier := newTestNotifier(func(render.Request) outcome {
		sends++
		return outcome{text: "temporary failure"}
	}, func(Channel) (string, bool) {
		reads++
		return "", false
	})
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.Local)
	policy := settings.Policy{SendAttention: true, QuietStart: "11:00", QuietEnd: "13:00"}
	if got := notifier.SendTest(policy, CustomHTTP, testConfig(), now); got != "未发：总开关未开" {
		t.Fatal(got)
	}
	policy.MasterEnabled, policy.SendAttention = true, false
	if got := notifier.SendTest(policy, CustomHTTP, testConfig(), now); got != "未发：该类事件已关闭" {
		t.Fatal(got)
	}
	if reads != 0 || sends != 0 {
		t.Fatalf("disabled test reached credentials or network: %d %d", reads, sends)
	}
	policy.SendAttention = true
	if got := notifier.SendTest(policy, CustomHTTP, testConfig(), now); got != "失败：temporary failure" || sends != 1 || reads != 1 {
		t.Fatalf("manual send: %q, reads=%d sends=%d", got, reads, sends)
	}
	if len(notifier.Recent()) != 3 || notifier.ThrottleKeys() != 0 {
		t.Fatal("manual test history or throttle disagrees with decision")
	}
}

func TestRateLimitAndEscalatedChannelDoNotRetry(t *testing.T) {
	calls := 0
	result := outcome{throttled: true, text: "服务端返回 429"}
	notifier := newTestNotifier(func(render.Request) outcome {
		calls++
		return result
	}, func(Channel) (string, bool) { return "", false })
	for range EscalateAfterFailures {
		if got := notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{}); got != result.text {
			t.Fatal(got)
		}
	}
	if calls != EscalateAfterFailures || len(notifier.Escalations()) != 0 {
		t.Fatalf("rate limits retried or escalated: %d %v", calls, notifier.Escalations())
	}
	result = outcome{text: "temporary failure"}
	for range EscalateAfterFailures {
		notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	}
	before := calls
	notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	if calls != before+1 || len(notifier.Escalations()) != 1 {
		t.Fatalf("escalated channel retried or reset: %d %v", calls-before, notifier.Escalations())
	}
	result = outcome{accepted: true}
	notifier.Dispatch(testInputs(), testPolicy(), CustomHTTP, testConfig(), Presence{})
	if len(notifier.Escalations()) != 0 || notifier.ThrottleKeys() != 1 {
		t.Fatal("success did not clear escalation and commit throttle")
	}
}

// The throttle key is AgentID|Kind plus a time window. That answers "was something
// of this kind sent recently", not "was this event sent". Two consequences the
// window cannot handle: an event re-delivered after the window expires looks new,
// and a retry inside the window is indistinguishable from a second event. The
// queue's own event ID is what separates them.
func TestAcceptedEventIdentityIsNotSentTwice(t *testing.T) {
	var requests []render.Request
	notifier := newTestNotifier(func(request render.Request) outcome {
		requests = append(requests, request)
		return outcome{accepted: true, text: "已受理"}
	}, func(Channel) (string, bool) { return "", false })

	inputs := render.Inputs{AgentID: "codex", AgentName: "Codex", Kind: render.EventCompleted, EventID: "event-42"}
	// ThrottleSeconds is 1 here so the window cannot be what gates the second send:
	// the identity is the only thing that can refuse it.
	policy := settings.Policy{MasterEnabled: true, SendCompleted: true, ThrottleSeconds: 1}
	notifier.Dispatch(inputs, policy, CustomHTTP, testConfig(), Presence{})
	if len(requests) != 1 {
		t.Fatalf("first delivery: %d requests, want 1", len(requests))
	}
	// Move well past the window, then deliver the same event again.
	notifier.now = func() time.Time { return time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC) }
	notifier.Dispatch(inputs, policy, CustomHTTP, testConfig(), Presence{})
	if len(requests) != 1 {
		t.Fatalf("the same event identity must not be sent twice, even past the throttle window: %d requests", len(requests))
	}
	// A different event of the same kind is not a repeat.
	notifier.Dispatch(render.Inputs{AgentID: "codex", AgentName: "Codex", Kind: render.EventCompleted, EventID: "event-43"},
		policy, CustomHTTP, testConfig(), Presence{})
	if len(requests) != 2 {
		t.Fatalf("a new event identity must still be sent: %d requests", len(requests))
	}
}

// A recall names one record by event identity, and the four answers have to stay
// distinct: "nothing carries that identity", "the platform already confirmed it
// arrived", "it was withdrawn before", and "withdrawn now". Collapsing them makes
// a refused withdrawal look like a successful one.
func TestRecallKeepsItsFourAnswersApart(t *testing.T) {
	var requests []render.Request
	notifier := newTestNotifier(func(request render.Request) outcome {
		requests = append(requests, request)
		return outcome{accepted: true, text: "已受理"}
	}, func(Channel) (string, bool) { return "", false })

	policy := settings.Policy{MasterEnabled: true, SendCompleted: true, ThrottleSeconds: 0}
	inputs := render.Inputs{AgentID: "codex", AgentName: "Codex", Kind: render.EventCompleted, EventID: "event-77"}
	notifier.Dispatch(inputs, policy, CustomHTTP, testConfig(), Presence{})
	if len(requests) != 1 {
		t.Fatalf("dispatch: %d requests, want 1", len(requests))
	}

	// Unknown identity: the answer must say so rather than pretend to withdraw.
	if got := notifier.Recall("event-does-not-exist", notifier.now()); got.Recall != RecallUnknown {
		t.Fatalf("an unknown identity: %q, want %q", got.Recall, RecallUnknown)
	}
	if got := notifier.Recall("", notifier.now()); got.Recall != RecallUnknown {
		t.Fatalf("an empty identity: %q, want %q", got.Recall, RecallUnknown)
	}

	// The record was accepted with delivery "accepted". DeliveryAccepted means the
	// platform confirmed it reached the recipient, so it is not withdrawable.
	first := notifier.Recall("event-77", notifier.now())
	if first.Recall != RecallDelivered {
		t.Fatalf("a confirmed delivery: %q, want %q", first.Recall, RecallDelivered)
	}
	if first.Attempt == nil || first.Attempt.RecalledAtMS != 0 {
		t.Fatalf("a refused recall must not stamp the record: %+v", first.Attempt)
	}

	// The same identity a second time must say "already" once a recall succeeded,
	// which needs an accepted-but-unconfirmed record. Send one whose delivery state
	// stays unknown.
	unconfirmed := newTestNotifier(func(render.Request) outcome {
		return outcome{acceptanceUnknown: true, text: "已提交，未确认"}
	}, func(Channel) (string, bool) { return "", false })
	unconfirmedInputs := render.Inputs{AgentID: "codex", AgentName: "Codex", Kind: render.EventCompleted, EventID: "event-78"}
	unconfirmed.Dispatch(unconfirmedInputs, policy, CustomHTTP, testConfig(), Presence{})
	withdrawn := unconfirmed.Recall("event-78", unconfirmed.now())
	if withdrawn.Recall != "" {
		t.Fatalf("an unconfirmed record must be withdrawable, got %q", withdrawn.Recall)
	}
	if withdrawn.Attempt == nil || withdrawn.Attempt.RecalledAtMS == 0 {
		t.Fatalf("a successful recall must stamp the record: %+v", withdrawn.Attempt)
	}
	again := unconfirmed.Recall("event-78", unconfirmed.now())
	if again.Recall != RecallAlready {
		t.Fatalf("a second recall: %q, want %q", again.Recall, RecallAlready)
	}
	// The record stays in the history: the message did go out.
	recent := unconfirmed.Recent()
	if len(recent) != 1 || recent[0].EventID != "event-78" || recent[0].RecalledAtMS == 0 {
		t.Fatalf("the withdrawn record must remain visible: %+v", recent)
	}
}

// An empty identity cannot name a record, so it must be refused as unknown and must
// not touch anything. Distinguishing this from "no record carries that identity"
// needs its own case: both return RecallUnknown, but only the empty one can arrive
// from a caller that forgot to pass the identity at all.
func TestRecallWithNoIdentityTouchesNothing(t *testing.T) {
	var requests int
	notifier := newTestNotifier(func(render.Request) outcome {
		requests++
		return outcome{acceptanceUnknown: true, text: "已提交，未确认"}
	}, func(Channel) (string, bool) { return "", false })
	policy := settings.Policy{MasterEnabled: true, SendCompleted: true, ThrottleSeconds: 0}
	notifier.Dispatch(render.Inputs{AgentID: "codex", AgentName: "Codex", Kind: render.EventCompleted, EventID: "event-90"},
		policy, CustomHTTP, testConfig(), Presence{})
	if requests != 1 {
		t.Fatalf("dispatch: %d, want 1", requests)
	}
	// A dispatch that carries no identity must still be refused a recall, and the
	// real record must keep its zero recall stamp.
	notifier.Dispatch(render.Inputs{AgentID: "codex", AgentName: "Codex", Kind: render.EventCompleted},
		policy, CustomHTTP, settings.ChannelConfig{URLTemplate: "https://example.test/send", BodyTemplate: "title={title}"}, Presence{})
	got := notifier.Recall("", notifier.now())
	if got.Recall != RecallUnknown {
		t.Fatalf("an empty identity: %q, want %q", got.Recall, RecallUnknown)
	}
	recent := notifier.Recent()
	for _, attempt := range recent {
		if attempt.RecalledAtMS != 0 {
			t.Fatalf("an empty identity must not stamp any record: %+v", attempt)
		}
	}
}

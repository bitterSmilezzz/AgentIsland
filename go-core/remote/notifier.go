package remote

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"agentisland.local/core/render"
	"agentisland.local/core/settings"
)

const (
	HistoryLimit          = 20
	EscalateAfterFailures = 3
	RetryDelay            = 5 * time.Second
	throttleLimit         = 200
)

// Result is one delivery answer in structured form, for callers that must
// decide what to do next rather than read a sentence.
//
// The text is still the human summary and stays the source of truth for the
// interface. The kind exists because parsing Chinese copy to find out whether
// an alert was blocked by a policy gate or failed at the transport is exactly
// the kind of coupling that breaks silently: someone reword a message and a
// caller quietly starts treating "not sent" as "sent".
type Result struct {
	Kind  ResultKind
	Text  string
	Tries int
	// Channel is the channel that was attempted, empty when nothing was tried.
	Channel Channel
}

// ResultKind classifies one delivery answer.
type ResultKind string

const (
	// ResultAccepted means the platform took the message.
	ResultAccepted ResultKind = "accepted"
	// ResultUnconfirmed means the message may have been accepted, but no conclusive acknowledgement arrived.
	ResultUnconfirmed ResultKind = "unconfirmed"
	// ResultGated means a policy gate declined: master switch, event kind,
	// quiet hours, away-only, throttle. Nothing left the machine.
	ResultGated ResultKind = "gated"
	// ResultUnconfigured means the channel cannot be used as configured.
	ResultUnconfigured ResultKind = "unconfigured"
	// ResultFailed means a send was attempted and did not get through.
	ResultFailed ResultKind = "failed"
)

// DeliveryState is how far a message is known to have got. Four states: the
// honest answers to "did they receive it" on a plain SMTP submission, plus the
// case where the conversation ended before the server's final word arrived.
// That last one is not a failure claim — the body may already be delivered —
// so it must never be replayed, which is why it needs its own value.
type DeliveryState string

const (
	// DeliveryUnknown means nothing is known. It is the state before a send and
	// the state after a failure that says nothing about the recipient.
	DeliveryUnknown DeliveryState = "unknown"
	// DeliveryAccepted means the receiving server took the message. That is not
	// delivery: the same 250 also covers "queued and later rejected", and only a
	// bounce would say otherwise — which this build cannot receive.
	DeliveryAccepted DeliveryState = "accepted"
	// DeliveryBounced means the receiving server refused the recipient with a
	// 5xx at RCPT. The address is wrong or the mailbox is closed.
	DeliveryBounced DeliveryState = "bounced"
	// DeliveryUnconfirmed means the message may have been accepted but no conclusive
	// acknowledgement came back. It is not a failure claim: the body may already be
	// in the recipient's mailbox, so it must not be replayed.
	DeliveryUnconfirmed DeliveryState = "unconfirmed"
)

// Label is the operator-facing wording. Accepted never claims delivery, because
// no part of this build can observe delivery.
func (s DeliveryState) Label() string {
	switch s {
	case DeliveryAccepted:
		return "已受理，未确认送达"
	case DeliveryBounced:
		return "已退信，地址被拒"
	case DeliveryUnconfirmed:
		return "未确认受理，未继续重发"
	default:
		return "未确认"
	}
}

// Attempt is the redacted result shown in recent notifications.
//
// EventID and RecalledAtMS exist for the same reason the identity gate does:
// "which notification is this" cannot be answered from a title and a timestamp,
// and a recall has to name one record rather than a stretch of time. The record
// stays in the history after a recall: deleting it would make a withdrawal
// indistinguishable from a delivery that never happened.
type Attempt struct {
	AtMS          int64         `json:"atMs"`
	Title         string        `json:"title"`
	Text          string        `json:"text"`
	Accepted      bool          `json:"accepted"`
	Delivery      DeliveryState `json:"delivery"`
	DeliveryLabel string        `json:"deliveryLabel"`
	EventID       string        `json:"eventId,omitempty"`
	RecalledAtMS  int64         `json:"recalledAtMs,omitempty"`
}

// Notifier owns the process-local history and retry state for notification sends.
type Notifier struct {
	mu       sync.Mutex
	inFlight map[string]struct{}
	throttle map[string]time.Time
	// delivered remembers the event identities that were already accepted. The
	// time-window gate cannot answer "have I sent this event before": a window
	// expiry makes an old event look new again, and a retry of the same event
	// inside the window is indistinguishable from a second event of the same kind.
	// Bounded like the throttle table: this is a guard against repeats, not an
	// audit log, whose record lives in the ledger.
	delivered     map[string]time.Time
	history       []Attempt
	failureStreak map[Channel]int
	escalated     map[Channel]bool
	now           func() time.Time
	perform       func(render.Request) outcome
	secret        func(Channel) (string, bool)
	retryDelay    time.Duration
	latency       Latency
}

func NewNotifier() *Notifier {
	return &Notifier{
		inFlight:      make(map[string]struct{}),
		throttle:      make(map[string]time.Time),
		delivered:     make(map[string]time.Time),
		failureStreak: make(map[Channel]int),
		escalated:     make(map[Channel]bool),
		now:           time.Now,
		perform:       func(request render.Request) outcome { return perform(request, time.Now()) },
		secret:        SecretReadFor,
		retryDelay:    RetryDelay,
	}
}

// NewNotifierWithProbe injects a test probe. Production must use NewNotifier
// so the real transport and Keychain reader stay in the send path.
func NewNotifierWithProbe(accept func(render.Request) bool, secret func(Channel) (string, bool)) *Notifier {
	notifier := NewNotifier()
	notifier.perform = func(request render.Request) outcome {
		if accept(request) {
			return outcome{accepted: true}
		}
		return outcome{text: "probe failure"}
	}
	notifier.secret, notifier.retryDelay = secret, 0
	return notifier
}

func attemptText(result outcome, tries int) string {
	if result.accepted {
		if tries > 1 {
			return fmt.Sprintf("平台已受理（重试 %d 次后）", tries-1)
		}
		return "平台已受理"
	}
	if result.throttled {
		return result.text
	}
	if result.acceptanceUnknown {
		return "未确认受理：" + result.text + "，为避免重复未继续重发"
	}
	text := "失败：" + result.text
	if tries > 1 {
		return text + fmt.Sprintf("；重试 %d 次仍未送达", tries-1)
	}
	if result.permanent {
		return text + "（对端明确拒绝，重试无用）"
	}
	return text
}

// Dispatch runs one automatic send synchronously. Engine callers must invoke
// it outside the sampling loop and engine lock.
func (n *Notifier) Dispatch(inputs render.Inputs, policy settings.Policy, channel Channel, config settings.ChannelConfig, presence Presence) string {
	result := n.DispatchResult(inputs, policy, channel, config, presence)
	return result.Text
}

// DispatchResult is Dispatch plus the classification of what happened, so a
// caller can act on "the user's switch said no" differently from "the send
// failed". Both still go through the same gates in the same order.
func (n *Notifier) DispatchResult(inputs render.Inputs, policy settings.Policy, channel Channel, config settings.ChannelConfig, presence Presence) Result {
	return n.dispatchResult(inputs, policy, channel, config, presence, n.now(), false)
}

// SendTest skips timing gates, throttling and retries. Both policy switches
// still apply before reading any credential.
func (n *Notifier) SendTest(policy settings.Policy, channel Channel, config settings.ChannelConfig, now time.Time) string {
	inputs := render.Inputs{AgentID: "agentisland-test", AgentName: "AgentIsland", Kind: render.EventAttention}
	return n.attempt(inputs, policy, channel, config, Presence{}, now, true)
}

func (n *Notifier) attempt(inputs render.Inputs, policy settings.Policy, channel Channel, config settings.ChannelConfig, presence Presence, now time.Time, test bool) string {
	return n.dispatchResult(inputs, policy, channel, config, presence, now, test).Text
}

func (n *Notifier) dispatchResult(inputs render.Inputs, policy settings.Policy, channel Channel, config settings.ChannelConfig, presence Presence, now time.Time, test bool) Result {
	policy = Normalize(policy)
	message := render.Render(inputs, config)
	attempt := Attempt{AtMS: now.UnixMilli(), Title: message.Title, Delivery: DeliveryUnknown, DeliveryLabel: DeliveryUnknown.Label(), EventID: inputs.EventID}
	// A gate that declines is not a failure: nothing was attempted. Keeping the
	// three outcomes apart here is what lets a caller decide whether to try
	// again later without parsing the sentence.
	decline := func(kind ResultKind, text string) Result {
		attempt.Text = text
		n.record(attempt)
		return Result{Kind: kind, Text: text, Channel: channel}
	}
	if !policy.MasterEnabled {
		return decline(ResultGated, "未发：总开关未开")
	}
	if !EventKind(inputs.Kind).Allowed(policy) {
		return decline(ResultGated, "未发：该类事件已关闭")
	}
	if !test {
		if InQuietHours(policy, now.Hour()*60+now.Minute()) {
			return decline(ResultGated, "未发：静默时段")
		}
		if policy.OnlyWhenAway && !IsAway(policy, presence) {
			return decline(ResultGated, "未发：有人在机器前（"+PresentReason(policy, presence)+"）")
		}
	}
	renderedChannel, ok := render.ParseChannel(string(channel))
	if !ok {
		return decline(ResultUnconfigured, "未配置：通道不可用")
	}
	var credential *string
	if channel != Ntfy {
		if value, present := n.secret(channel); present {
			credential = &value
		}
	}
	if missing := channel.MissingField(config, credential != nil); missing != "" {
		return decline(ResultUnconfigured, "未配置："+missing)
	}
	key := inputs.AgentID + "|" + string(inputs.Kind)
	if !test && !n.claim(key, inputs.EventID, now, time.Duration(policy.ThrottleSeconds)*time.Second) {
		return decline(ResultGated, "未发：节流命中")
	}
	request := render.RenderRequest(message, renderedChannel, config, credential, false)
	started := time.Now()
	result := n.perform(request)
	tries := 1
	if !test && !result.accepted && !result.permanent && !result.throttled && !result.acceptanceUnknown && !n.isEscalated(channel) {
		time.Sleep(n.retryDelay)
		result = n.perform(request)
		tries++
	}
	n.latency.Record(time.Since(started).Milliseconds())
	n.noteResult(channel, key, inputs.EventID, now, result, test)
	kind := ResultFailed
	if result.accepted {
		kind = ResultAccepted
		attempt.Accepted = true
		attempt.Delivery = DeliveryAccepted
		attempt.DeliveryLabel = DeliveryAccepted.Label()
	} else if result.acceptanceUnknown {
		kind = ResultUnconfirmed
		attempt.Delivery = DeliveryUnconfirmed
		attempt.DeliveryLabel = DeliveryUnconfirmed.Label()
	} else if result.bounced {
		// The server refused the recipient, which is a delivery verdict rather
		// than a transport failure: something did answer, and it said no to this
		// address. Recording it as plain "failed" would hide the one bounce the
		// submission conversation actually reports.
		attempt.Delivery = DeliveryBounced
		attempt.DeliveryLabel = DeliveryBounced.Label()
	}
	text := attemptText(result, tries)
	attempt.Text = text
	n.record(attempt)
	return Result{Kind: kind, Text: text, Tries: tries, Channel: channel}
}
func (n *Notifier) claim(key, eventID string, now time.Time, window time.Duration) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	// An event identity is checked before anything else: if this event was already
	// accepted once, a second delivery of it is a repeat no matter how long the
	// window was, and no matter what the clock says.
	if eventID != "" {
		if _, sent := n.delivered[eventID]; sent {
			return false
		}
	}
	if _, busy := n.inFlight[key]; busy {
		return false
	}
	if last, ok := n.throttle[key]; ok && now.Sub(last) < window {
		return false
	}
	n.inFlight[key] = struct{}{}
	return true
}

func (n *Notifier) isEscalated(channel Channel) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.escalated[channel]
}

func (n *Notifier) noteResult(channel Channel, key, eventID string, now time.Time, result outcome, test bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !test {
		delete(n.inFlight, key)
	}
	switch {
	case result.accepted:
		if !test {
			n.throttle[key] = now
			// Remember the identity of the event that was accepted, so the same
			// event arriving again is a repeat rather than a new notification.
			if eventID != "" {
				n.delivered[eventID] = now
				if len(n.delivered) > throttleLimit {
					var oldestEvent string
					var oldestAt time.Time
					for candidate, at := range n.delivered {
						if oldestEvent == "" || at.Before(oldestAt) || (at.Equal(oldestAt) && candidate < oldestEvent) {
							oldestEvent, oldestAt = candidate, at
						}
					}
					delete(n.delivered, oldestEvent)
				}
			}
			if len(n.throttle) > throttleLimit {
				var oldestKey string
				var oldest time.Time
				for candidate, at := range n.throttle {
					if oldestKey == "" || at.Before(oldest) || (at.Equal(oldest) && candidate < oldestKey) {
						oldestKey, oldest = candidate, at
					}
				}
				delete(n.throttle, oldestKey)
			}
		}
		delete(n.failureStreak, channel)
		delete(n.escalated, channel)
	case result.permanent || result.throttled || result.acceptanceUnknown:
		// Only consecutive errors known to have failed count toward escalation.
		delete(n.failureStreak, channel)
	default:
		n.failureStreak[channel]++
		if n.failureStreak[channel] >= EscalateAfterFailures {
			n.escalated[channel] = true
		}
	}
}

func (n *Notifier) record(attempt Attempt) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.history) == HistoryLimit {
		copy(n.history, n.history[1:])
		n.history[HistoryLimit-1] = attempt
		return
	}
	n.history = append(n.history, attempt)
}

// RecallRefusal is why a recall did not take effect. Each value is a different
// answer for the operator, and collapsing them would make "there is nothing to
// withdraw" look like "the withdrawal was refused".
type RecallRefusal string

const (
	// RecallUnknown means no notification carries that event identity. Either the
	// event was never dispatched, or its record has already left the bounded history.
	RecallUnknown RecallRefusal = "unknown"
	// RecallDelivered means the platform confirmed the message reached the recipient.
	// A withdrawal cannot undo that, so it is refused rather than silently marked: a
	// record that says "recalled" for a message the user already read is a lie.
	RecallDelivered RecallRefusal = "delivered"
	// RecallAlready means the record was already withdrawn; recalling it again is a
	// no-op, not a second withdrawal.
	RecallAlready RecallRefusal = "already"
)

// RecallResult reports what happened, so a caller can say it precisely.
type RecallResult struct {
	EventID string        `json:"eventId"`
	AtMS    int64         `json:"atMs"`
	Recall  RecallRefusal `json:"recall,omitempty"`
	Attempt *Attempt      `json:"attempt,omitempty"`
}

// Recall withdraws the notification recorded for one event identity. The record
// stays in the history with a recall timestamp: the message did go out, and a
// history that hides it would misreport the past. The identity gate is unchanged,
// so a recalled event still will not be sent a second time.
func (n *Notifier) Recall(eventID string, now time.Time) RecallResult {
	n.mu.Lock()
	defer n.mu.Unlock()
	result := RecallResult{EventID: eventID, AtMS: now.UnixMilli()}
	if eventID == "" {
		result.Recall = RecallUnknown
		return result
	}
	for index := len(n.history) - 1; index >= 0; index-- {
		attempt := &n.history[index]
		if attempt.EventID != eventID {
			continue
		}
		if attempt.RecalledAtMS != 0 {
			result.Recall = RecallAlready
			copy := *attempt
			result.Attempt = &copy
			return result
		}
		// A confirmed delivery is not withdrawable. "Accepted" and "unconfirmed"
		// are still open questions, so those can be withdrawn.
		if attempt.Delivery == DeliveryAccepted && attempt.Accepted {
			result.Recall = RecallDelivered
			copy := *attempt
			result.Attempt = &copy
			return result
		}
		attempt.RecalledAtMS = now.UnixMilli()
		copy := *attempt
		result.Attempt = &copy
		return result
	}
	result.Recall = RecallUnknown
	return result
}

func (n *Notifier) Recent() []Attempt {
	n.mu.Lock()
	defer n.mu.Unlock()
	result := make([]Attempt, len(n.history))
	for i, attempt := range n.history {
		result[len(result)-1-i] = attempt
	}
	return result
}

func (n *Notifier) Escalations() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	result := []string{}
	for channel := range n.escalated {
		result = append(result, string(channel))
	}
	sort.Strings(result)
	return result
}

func (n *Notifier) LatencySummary() LatencySummary {
	return n.latency.Summary()
}

func (n *Notifier) ThrottleKeys() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.throttle)
}

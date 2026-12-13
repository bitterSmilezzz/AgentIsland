package render

import "agentisland.local/core/settings"

// NTFY_BYTE_LIMIT is the public ntfy server single-message cap; exceeding it
// is answered with 400.
const NTFYByteLimit = 4096

type EventKind string

const (
	EventCompleted EventKind = "completed"
	EventAttention EventKind = "attention"
	EventCostSpike EventKind = "costSpike"
	EventQuestion  EventKind = "question"
	EventFailure   EventKind = "failure"
	EventReview    EventKind = "review"
	EventSchedule  EventKind = "schedule"
	EventChief     EventKind = "chief"
)

func ParseEventKind(raw string) (EventKind, bool) {
	switch raw {
	case "completed", "attention", "costSpike", "question", "failure", "review", "schedule", "chief":
		return EventKind(raw), true
	default:
		return "", false
	}
}

type Channel string

const (
	ChannelNtfy       Channel = "ntfy"
	ChannelFeishuBot  Channel = "feishuBot"
	ChannelWechatPush Channel = "wechatPushPlus"
	ChannelQqPush     Channel = "qqPushPlus"
	ChannelQqOneBot   Channel = "qqOneBot"
	ChannelCustomHTTP Channel = "customHTTP"
	ChannelSmtpEmail  Channel = "smtpEmail"
)

func ParseChannel(raw string) (Channel, bool) {
	switch raw {
	case "ntfy", "feishuBot", "wechatPushPlus", "qqPushPlus", "qqOneBot", "customHTTP", "smtpEmail":
		return Channel(raw), true
	default:
		return "", false
	}
}

// ResolveKind maps a stored channel name to a channel. An unknown name keeps
// being reported to the UI instead of being swallowed: silently falling back
// would write the user edits into the wrong key while their real config stays
// where it was.
func ResolveKind(raw *string) (Channel, *string) {
	if raw == nil {
		return ChannelNtfy, nil
	}
	if channel, ok := ParseChannel(*raw); ok {
		return channel, nil
	}
	return ChannelNtfy, raw
}

// Inputs is one event worth of outbound input. agent_id drives throttling
// while agent_name is only ever displayed: display names come from callers
// that can change them, and a new name per event would bypass throttling.
type Inputs struct {
	AgentName string
	AgentID   string
	// EventID is the queue's own identity for this event. When a caller has one,
	// it is what makes a repeat a repeat: AgentID|Kind throttles by time window,
	// which cannot tell "the same event again" from "a new event in the same
	// window". Empty means the caller cannot identify the event, and only the
	// time-window gate applies.
	EventID      string
	Kind         EventKind
	Seconds      float64
	ActionDetail *string
	Message      *string
}

func NewInputs(agentName string, kind EventKind, seconds float64) Inputs {
	return Inputs{AgentName: agentName, AgentID: agentName, Kind: kind, Seconds: seconds}
}

type Message struct {
	Title  string `json:"title"`
	Body   string `json:"body"`
	Urgent bool   `json:"urgent"`
}

type HttpField struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type SmtpTarget struct {
	Host     string `json:"host"`
	Port     int64  `json:"port"`
	User     string `json:"user"`
	Password string `json:"password"`
	From     string `json:"from"`
	To       string `json:"to"`
}

type Request struct {
	URL           string      `json:"url"`
	Method        string      `json:"method"`
	Headers       []HttpField `json:"headers"`
	Body          string      `json:"body"`
	SMTP          *SmtpTarget `json:"smtp"`
	ResponseCheck *Channel    `json:"responseCheck"`
}

// Preview is the masked description of what would leave this machine.
type Preview struct {
	Title          string `json:"title"`
	Body           string `json:"body"`
	RequestSummary string `json:"requestSummary"`
}

// PreviewArgs mirrors the Rust command arguments: what the UI sends is what
// gets rendered, missing fields fall back to the example values.
type PreviewArgs struct {
	AgentName    string  `json:"agentName"`
	Kind         string  `json:"kind"`
	Seconds      float64 `json:"seconds"`
	ActionDetail *string `json:"actionDetail"`
	Message      *string `json:"message"`
}

type ChannelConfig = settings.ChannelConfig

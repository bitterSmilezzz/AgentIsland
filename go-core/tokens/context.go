package tokens

import (
	"encoding/json"
	"strings"
	"unicode"

	"agentisland.local/core/prompts"
)

// ContextFact is the recorded conversation context of a usage row: which
// session service and which requested model produced it. It never names an
// endpoint or an account.
type ContextFact struct {
	Provider       string
	RequestedModel string
}

// Key identifies a fact so rows with the same context merge.
func (f ContextFact) Key() ContextKey {
	return ContextKey{Provider: f.Provider, RequestedModel: f.RequestedModel}
}

// ContextCursor tracks the session records that precede a usage row. Only the
// current baseline is eligible: an older turn never inherits the newest facts.
type ContextCursor struct {
	thread   string
	session  string
	turn     string
	provider string
	model    string
	fact     *ContextFact
}

// Observe reads a session_meta or turn_context record.
func (c *ContextCursor) Observe(line string) {
	if !strings.Contains(line, "\"session_meta\"") && !strings.Contains(line, "\"turn_context\"") {
		return
	}
	var doc struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	if json.Unmarshal([]byte(line), &doc) != nil {
		*c = ContextCursor{}
		return
	}
	switch doc.Type {
	case "session_meta":
		*c = ContextCursor{}
		c.thread = contextIdentity(doc.Payload["id"])
		c.session = contextIdentity(doc.Payload["session_id"])
		c.provider = contextLabel(doc.Payload["model_provider"])
	case "turn_context":
		c.turn = contextIdentity(doc.Payload["turn_id"])
		c.model = contextLabel(doc.Payload["model"])
	}
	next := ContextFact{Provider: c.provider, RequestedModel: c.model}
	if next.Provider == "" && next.RequestedModel == "" {
		c.fact = nil
		return
	}
	c.fact = &next
}

// FactFor returns the context of a usage row when its identity matches the
// recorded session, session and turn.
func (c *ContextCursor) FactFor(line string) *ContextFact {
	if c.fact == nil {
		return nil
	}
	var doc struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
	}
	if json.Unmarshal([]byte(line), &doc) != nil || doc.Type != "token_usage_record" {
		return nil
	}
	if c.thread == "" || c.thread != contextIdentity(doc.Payload["thread_id"]) {
		return nil
	}
	if c.session == "" || c.session != contextIdentity(doc.Payload["session_id"]) {
		return nil
	}
	if c.turn == "" || c.turn != contextIdentity(doc.Payload["turn_id"]) {
		return nil
	}
	if contextIdentity(doc.Payload["response_id"]) == "" {
		return nil
	}
	fact := *c.fact
	return &fact
}

func contextIdentity(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	if text == "" || len(text) > 128 {
		return ""
	}
	for _, r := range text {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '_' {
			return ""
		}
	}
	return text
}

func contextLabel(value any) string {
	text, ok := value.(string)
	if !ok {
		return ""
	}
	if text == "" || len(text) > 160 {
		return ""
	}
	for _, r := range text {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_./", r) {
			return ""
		}
	}
	if strings.HasPrefix(text, "/") || strings.Contains(text, "..") {
		return ""
	}
	if prompts.KnownPrivate(text) {
		return ""
	}
	return text
}

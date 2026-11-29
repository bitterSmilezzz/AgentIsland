// Package convert rewrites requests and responses between the four protocol
// shapes. It never guesses: a conversion is allowed only when every
// capability the request actually uses is supported by the target protocol,
// and "unknown" counts as unsupported.
package convert

import (
	"encoding/json"
	"fmt"

	"agentisland.local/core/gateway"
)

// ErrUnsupported reports a conversion the matrix does not allow.
var ErrUnsupported = fmt.Errorf("convert: unsupported conversion")

// Request is the protocol-neutral request shape.
type Request struct {
	Model       string
	System      string
	Messages    []Message
	Tools       []Tool
	ToolChoice  string
	MaxTokens   int
	Temperature *float64
	Stop        []string
	Stream      bool
	Reasoning   bool
}

// Message is one turn. Role is user, assistant or tool.
type Message struct {
	Role       string
	Parts      []Part
	ToolCalls  []ToolCall
	ToolCallID string
}

// Part is one content fragment.
type Part struct {
	Type     string // text or image
	Text     string
	ImageURL string
}

// Tool is one declared function.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// ToolCall is one assistant tool invocation.
type ToolCall struct {
	ID   string
	Name string
	Args json.RawMessage
}

// UsedCapabilities lists the capabilities this request relies on.
func (r Request) UsedCapabilities() []gateway.Capability {
	caps := []gateway.Capability{gateway.CapabilityUsage, gateway.CapabilityCancel}
	if r.Stream {
		caps = append(caps, gateway.CapabilityStreaming)
	}
	if len(r.Tools) > 0 {
		caps = append(caps, gateway.CapabilityTools)
	}
	if r.Reasoning {
		caps = append(caps, gateway.CapabilityReasoning)
	}
	return caps
}

// CheckTarget fails when any used capability is not supported by target.
func (r Request) CheckTarget(target gateway.Protocol) error {
	for _, cap := range r.UsedCapabilities() {
		if !gateway.Lookup(target, cap).Usable() {
			return fmt.Errorf("%w: %s does not support %s", ErrUnsupported, target, cap)
		}
	}
	return nil
}

// Response is the protocol-neutral reply shape.
type Response struct {
	ID           string
	Parts        []Part
	ToolCalls    []ToolCall
	FinishReason string
	InputTokens  int
	OutputTokens int
}

// Package convert translates the common subset of model API wire formats.
package convert

import (
	"encoding/json"
	"errors"
	"fmt"

	"agentisland.local/core/gateway"
)

// Neutral finish reasons. Each adapter maps its own wire value to these.
const (
	finishStop     = "stop"
	finishLength   = "length"
	finishTool     = "tool_use"
	finishFilter   = "content_filter"
	finishSequence = "stop_sequence"
)

// ErrUnsupported reports a feature that cannot be converted without loss.
var ErrUnsupported = errors.New("convert: unsupported conversion")

func unsupported(feature string) error {
	return fmt.Errorf("%w: %s", ErrUnsupported, feature)
}

// Request is the protocol-neutral request shape.
type Request struct {
	Model             string
	System            string
	Messages          []Message
	Tools             []Tool
	ToolChoice        string
	ToolChoiceName    string
	ParallelToolCalls *bool
	MaxTokens         int
	Temperature       *float64
	TopP              *float64
	Stop              []string
	Stream            bool
	Reasoning         bool
}

// Message is one turn. Role is user, assistant or tool.
type Message struct {
	Role       string
	Parts      []Part
	ToolCalls  []ToolCall
	ToolCallID string
	// ToolError marks a tool result the provider reported as failed. Only
	// Messages has a field for it; the other protocols keep the text and lose
	// the flag, which is a deliberate, recorded loss rather than a refusal.
	ToolError bool
}

// Part is a text fragment or an image represented by a URL or data URL.
type Part struct {
	Type     string
	Text     string
	ImageURL string
}

// Tool is one declared function.
type Tool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	Strict      *bool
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
	if len(r.Tools) > 0 || r.ToolChoice != "" || r.ParallelToolCalls != nil || hasToolHistory(r.Messages) {
		caps = append(caps, gateway.CapabilityTools)
	}
	if r.Reasoning {
		caps = append(caps, gateway.CapabilityReasoning)
	}
	return caps
}

func hasToolHistory(messages []Message) bool {
	for _, m := range messages {
		if len(m.ToolCalls) > 0 || m.Role == "tool" {
			return true
		}
	}
	return false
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

// Response is the protocol-neutral reply. Input tokens include cached input.
type Response struct {
	ID                    string
	Model                 string
	CreatedAt             int64
	Parts                 []Part
	ToolCalls             []ToolCall
	FinishReason          string
	UsageKnown            bool
	InputTokens           int
	OutputTokens          int
	CachedInputTokens     int
	CacheWriteInputTokens int
	ReasoningTokens       int
}

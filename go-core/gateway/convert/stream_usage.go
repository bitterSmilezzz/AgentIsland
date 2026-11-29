package convert

import (
	"encoding/json"
	"math"

	"agentisland.local/core/gateway"
)

// NativeStreamUsage reads the accounting envelope independently of content
// translation. Providers may send content extensions that only their own
// clients understand, while still reporting the standard usage fields.
type NativeStreamUsage struct {
	usage    *Usage
	messages messagesStreamUsage
}

func (o *NativeStreamUsage) Usage() *Usage { return o.usage }

func (o *NativeStreamUsage) Observe(protocol gateway.Protocol, payload []byte) {
	switch protocol {
	case gateway.ProtocolChat:
		var event struct {
			Usage *chatUsage `json:"usage"`
		}
		if json.Unmarshal(payload, &event) == nil && event.Usage != nil {
			u := event.Usage
			o.usage = streamUsageSnapshot(u.Prompt, u.Completion, u.Total, u.PromptDetails.Cached, 0, u.CompletionDetails.Reasoning)
		}
	case gateway.ProtocolMessages:
		var event struct {
			Type    string `json:"type"`
			Message struct {
				Usage *messagesStreamUsage `json:"usage"`
			} `json:"message"`
			Usage *messagesStreamUsage `json:"usage"`
		}
		if json.Unmarshal(payload, &event) != nil {
			return
		}
		switch event.Type {
		case "message_start":
			o.usage = o.messages.observe(event.Message.Usage)
		case "message_delta":
			o.usage = o.messages.observe(event.Usage)
		}
	case gateway.ProtocolResponses:
		var event struct {
			Type     string `json:"type"`
			Response struct {
				Usage *responsesUsage `json:"usage"`
			} `json:"response"`
		}
		if json.Unmarshal(payload, &event) == nil && (event.Type == "response.completed" || event.Type == "response.incomplete" || event.Type == "response.failed") && event.Response.Usage != nil {
			u := event.Response.Usage
			o.usage = streamUsageSnapshot(u.Input, u.Output, u.Total, u.InputDetails.Cached, u.InputDetails.CacheWrite, u.OutputDetails.Reasoning)
		}
	case gateway.ProtocolGemini:
		var event struct {
			Usage *geminiUsage `json:"usageMetadata"`
		}
		if json.Unmarshal(payload, &event) == nil && event.Usage != nil {
			o.usage, _ = event.Usage.streamUsage()
		}
	}
}

func streamUsageSnapshot(input, output, total *int, cacheRead, cacheWrite, reasoning int) *Usage {
	if input == nil || output == nil {
		return nil
	}
	usage := Usage{InputTokens: *input, OutputTokens: *output, CachedInputTokens: cacheRead, CacheWriteInputTokens: cacheWrite, ReasoningTokens: reasoning}
	if !validResponsesStreamUsage(usage) || (total != nil && *total != usage.InputTokens+usage.OutputTokens) {
		return nil
	}
	return &usage
}

// Messages reports uncached, cache-read and cache-write input separately.
// Pointers preserve a field from message_start when message_delta omits it.
type messagesStreamUsage struct {
	Input      *int `json:"input_tokens"`
	Output     *int `json:"output_tokens"`
	CacheRead  *int `json:"cache_read_input_tokens"`
	CacheWrite *int `json:"cache_creation_input_tokens"`
}

func (u *messagesStreamUsage) observe(next *messagesStreamUsage) *Usage {
	if next != nil {
		if next.Input != nil {
			u.Input = next.Input
		}
		if next.Output != nil {
			u.Output = next.Output
		}
		if next.CacheRead != nil {
			u.CacheRead = next.CacheRead
		}
		if next.CacheWrite != nil {
			u.CacheWrite = next.CacheWrite
		}
	}
	if u.Input == nil || u.Output == nil || *u.Input < 0 {
		return nil
	}
	var read, write int
	if u.CacheRead != nil {
		read = *u.CacheRead
	}
	if u.CacheWrite != nil {
		write = *u.CacheWrite
	}
	if read < 0 || write < 0 || read > math.MaxInt-*u.Input || write > math.MaxInt-*u.Input-read {
		return nil
	}
	input := *u.Input + read + write
	return streamUsageSnapshot(&input, u.Output, nil, read, write, 0)
}

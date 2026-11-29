package convert

// checkToolFlow enforces the invariant every protocol shares: an assistant
// tool call is answered immediately by one tool message per call, in order,
// and tool messages never appear on their own. A body that violates this is
// refused instead of being forwarded to a provider that would reject it with
// a less specific error.
// checkTrailingAssistant refuses a conversation that ends on assistant text.
// Chat treats it as "continue", Messages as a prefill, and Responses as
// history; rewriting one into another silently changes what the model is
// asked to do, so cross-protocol conversion declines it instead.
func checkTrailingAssistant(messages []Message) error {
	if len(messages) == 0 {
		return nil
	}
	last := messages[len(messages)-1]
	if last.Role == "assistant" && len(last.ToolCalls) == 0 {
		return unsupported("conversation ends with an assistant turn")
	}
	return nil
}

func checkToolFlow(messages []Message) error {
	for i := 0; i < len(messages); i++ {
		m := messages[i]
		if m.Role == "tool" {
			return unsupported("tool output without a preceding call")
		}
		if m.ToolCallID != "" {
			return unsupported("tool reference on a non-tool turn")
		}
		if m.Role != "assistant" || len(m.ToolCalls) == 0 {
			continue
		}
		pending := map[string]bool{}
		for _, call := range m.ToolCalls {
			if !validCall(call) {
				return unsupported("invalid function call")
			}
			if pending[call.ID] {
				return unsupported("duplicate function call")
			}
			pending[call.ID] = true
		}
		j := i + 1
		for ; j < len(messages) && messages[j].Role == "tool"; j++ {
			id := messages[j].ToolCallID
			if !pending[id] {
				return unsupported("tool output without a matching call")
			}
			delete(pending, id)
		}
		if len(pending) > 0 {
			return unsupported("unanswered function call")
		}
		i = j - 1
	}
	return nil
}

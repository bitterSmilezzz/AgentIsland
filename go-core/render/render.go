package render

import "strings"

// Render turns one event into the message that would be sent. It is a pure
// function: no network, no keychain, so the whole outbound copy is testable.
func Render(inputs Inputs, config ChannelConfig) Message {
	var state string
	switch inputs.Kind {
	case EventCompleted:
		state = "任务完成"
	case EventAttention:
		state = "等待你确认"
	case EventCostSpike:
		state = "消耗告警"
	case EventQuestion:
		state = "Agent 提问待答"
	case EventFailure:
		state = "任务失败"
	case EventReview:
		state = "等待审查"
	case EventSchedule:
		state = "调度提醒"
	case EventChief:
		state = "Chief 消息"
	default:
		state = "等待你确认"
	}
	title := inputs.AgentName + " · " + state
	qualifier := "刚刚"
	if inputs.Kind == EventCompleted {
		qualifier = "用时 " + DurationShort(inputs.Seconds)
	}
	lines := []string{inputs.AgentName + " · " + state + "（" + qualifier + "）"}
	if config.IncludeActionDetail {
		if inputs.ActionDetail != nil && *inputs.ActionDetail != "" {
			lines = append(lines, "动作："+FirstChars(*inputs.ActionDetail, 80))
		}
		if inputs.Message != nil && *inputs.Message != "" {
			lines = append(lines, FirstChars(*inputs.Message, 120))
		}
	}
	return Message{Title: title, Body: strings.Join(lines, "\n"), Urgent: inputs.Kind != EventCompleted}
}

type capped struct {
	url   string
	title string
	body  string
}

// clamp enforces the ntfy byte limit. Truncation protects the first line
// (which agent, which state) because that is the part that must arrive.
func clamp(message Message, url string) capped {
	body := message.Body
	if len(body) > NTFYByteLimit {
		lines := strings.Split(message.Body, "\n")
		head := ""
		if len(lines) > 0 {
			head = lines[0]
		}
		if len(lines) == 1 {
			// One long line: the whole budget goes to it.
			body = UTF8Clip(head, NTFYByteLimit)
		} else {
			// The first line is what must arrive, but it cannot claim the whole
			// budget: a first line longer than the limit used to be emitted verbatim
			// with room clamped to zero, so the assembled body overran NTFYByteLimit
			// by however much the head exceeded it. Clip the head first, then give
			// the remainder to the rest — the promise here is a byte budget, and the
			// first line has no exemption from it.
			// The newline that joins the head to the tail is part of the payload,
			// so the head gets the budget minus one byte — clipping it to the full
			// budget and then appending "\n" still overran by exactly that byte.
			head = UTF8Clip(head, NTFYByteLimit-1)
			room := NTFYByteLimit - len(head) - 1
			if room < 0 {
				room = 0
			}
			body = head + "\n" + UTF8Clip(strings.Join(lines[1:], "\n"), room)
		}
	}
	return capped{
		url:   url,
		title: UTF8Clip(HeaderValue(message.Title), 255),
		body:  body,
	}
}

// Fill substitutes {key} / {title} / {body}. The caller encodes each value for
// the target format first: the same placeholders need three different
// escapes in a query, a form body and a JSON document.
func Fill(template, key, title, body string) string {
	result := strings.ReplaceAll(template, "{key}", key)
	result = strings.ReplaceAll(result, "{title}", title)
	return strings.ReplaceAll(result, "{body}", body)
}

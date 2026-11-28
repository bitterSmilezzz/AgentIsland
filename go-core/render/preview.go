package render

import (
	"encoding/json"
	"strconv"
	"strings"
)

// MaskedPreview renders the request as display text with every credential
// masked. The preview exists so a user can see exactly which bytes would
// leave this machine before any of them do.
func (r Request) MaskedPreview() string {
	lines := []string{r.Method + " " + MaskedURL(r.URL)}
	for _, field := range r.Headers {
		value := field.Value
		if SensitiveHeader(field.Name) {
			value = Masked(value)
		}
		lines = append(lines, field.Name+": "+value)
	}
	if r.SMTP != nil {
		lines = append(lines, "SMTP "+r.SMTP.Host+":"+strconv.FormatInt(r.SMTP.Port, 10)+" 发信="+r.SMTP.From+" 收信="+r.SMTP.To)
		lines = append(lines, "密码=••••••")
	}
	if r.Body != "" {
		lines = append(lines, "")
		body := r.Body
		if r.ResponseCheck != nil {
			var document map[string]any
			if err := json.Unmarshal([]byte(body), &document); err == nil {
				for _, key := range []string{"token", "sign"} {
					if _, ok := document[key]; ok {
						document[key] = "••••••"
					}
				}
				if encoded, err := json.Marshal(document); err == nil {
					body = string(encoded)
				}
			}
		}
		lines = append(lines, body)
	}
	return strings.Join(lines, "\n")
}

// Preview renders the outbound message and the masked request description.
func BuildPreview(inputs Inputs, channel Channel, config ChannelConfig, secret *string) Preview {
	message := Render(inputs, config)
	request := RenderRequest(message, channel, config, secret, true)
	return Preview{
		Title:          message.Title,
		Body:           message.Body,
		RequestSummary: request.MaskedPreview(),
	}
}

// BuildInputs applies the command arguments, falling back to the example
// values the Rust command uses.
func BuildInputs(args PreviewArgs) Inputs {
	kind, ok := ParseEventKind(args.Kind)
	if !ok {
		kind = EventAttention
	}
	agent := args.AgentName
	if agent == "" {
		agent = "AgentIsland"
	}
	inputs := NewInputs(agent, kind, args.Seconds)
	inputs.ActionDetail = args.ActionDetail
	inputs.Message = args.Message
	return inputs
}

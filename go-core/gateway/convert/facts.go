package convert

import (
	"encoding/json"
	"strings"

	"agentisland.local/core/gateway"
)

// maxFactText bounds the text kept for a mention condition. A routing rule only
// needs a substring check, and keeping an unbounded prompt alive for it would
// hold the whole request in memory for the life of the decision.
const maxFactText = 8 << 10

// RequestFacts reads the routing facts this protocol's body actually carries.
//
// Only facts that are present in the bytes are reported. Project and touched
// path live on the client, so they stay nil here: a condition that needs them
// never matches, which is the documented behaviour of Facts ("a fact that
// cannot be read never satisfies a condition"). Reporting a guess instead would
// route on evidence the gateway never had.
func RequestFacts(protocol gateway.Protocol, body []byte) (gateway.Facts, error) {
	var facts gateway.Facts
	image := false
	text := strings.Builder{}
	turns := uint32(0)
	addText := func(value string) {
		if value == "" || text.Len() >= maxFactText {
			return
		}
		room := maxFactText - text.Len()
		if len(value) > room {
			value = value[:room]
		}
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		text.WriteString(value)
	}
	countTurn := func(role string) {
		switch role {
		case "user", "assistant", "model":
			if turns < ^uint32(0) {
				turns++
			}
		}
	}

	switch protocol {
	case gateway.ProtocolChat:
		var in chatRequest
		if err := json.Unmarshal(body, &in); err != nil {
			return gateway.Facts{}, err
		}
		for _, message := range in.Messages {
			countTurn(message.Role)
			parts, err := decodeChatParts(message.Content)
			if err != nil {
				return gateway.Facts{}, err
			}
			for _, part := range parts {
				if part.Type == "image" {
					image = true
				}
				addText(part.Text)
			}
		}
	case gateway.ProtocolMessages:
		var in struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			return gateway.Facts{}, err
		}
		for _, message := range in.Messages {
			countTurn(message.Role)
			var blocks []messagesBlock
			var single string
			if json.Unmarshal(message.Content, &single) == nil {
				addText(single)
				continue
			}
			if json.Unmarshal(message.Content, &blocks) != nil {
				continue
			}
			for _, block := range blocks {
				switch block.Type {
				case "image":
					image = true
				case "text":
					addText(block.Text)
				}
			}
		}
	case gateway.ProtocolResponses:
		var in struct {
			Input json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			return gateway.Facts{}, err
		}
		var single string
		if json.Unmarshal(in.Input, &single) == nil {
			addText(single)
			countTurn("user")
			break
		}
		var items []struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(in.Input, &items) != nil {
			break
		}
		for _, item := range items {
			switch item.Type {
			case "input_image":
				image = true
			case "input_text":
				var value string
				if json.Unmarshal(item.Content, &value) == nil {
					addText(value)
				}
			case "message":
				countTurn(item.Role)
				var parts []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				}
				if json.Unmarshal(item.Content, &parts) != nil {
					continue
				}
				for _, part := range parts {
					if part.Type == "input_image" || part.Type == "image_url" {
						image = true
					}
					addText(part.Text)
				}
			}
		}
	case gateway.ProtocolGemini:
		var in struct {
			Contents []struct {
				Role  string `json:"role"`
				Parts []struct {
					Text       *string         `json:"text"`
					InlineData json.RawMessage `json:"inlineData"`
					FileData   json.RawMessage `json:"fileData"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			return gateway.Facts{}, err
		}
		for _, content := range in.Contents {
			countTurn(content.Role)
			for _, part := range content.Parts {
				if !isNull(part.InlineData) || !isNull(part.FileData) {
					image = true
				}
				if part.Text != nil {
					addText(*part.Text)
				}
			}
		}
	default:
		return gateway.Facts{}, unsupported("routing facts for " + string(protocol))
	}

	hasImage := image
	facts.HasImage = &hasImage
	if contextText := text.String(); contextText != "" {
		facts.Context = &contextText
	}
	facts.ContextTurns = &turns
	return facts, nil
}

package convert

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"agentisland.local/core/gateway"
)

// Facts are the request attributes a protocol states outside the JSON body.
// Gemini names both the model and the streaming mode in the URL path, so a
// caller that received a Gemini request must pass them in. The other three
// protocols state both in the body, and passing facts for them is a caller
// bug: it is refused rather than ignored, because the body would win silently.
type Facts struct {
	Model  string
	Stream bool
}

// Convert rewrites a request. Same-protocol requests retain their original
// bytes, so a proxy that does not translate never re-serializes the client's
// JSON.
func Convert(from, to gateway.Protocol, facts Facts, body []byte) ([]byte, error) {
	if from == to {
		return body, nil
	}
	req, err := ParseRequest(from, facts, body)
	if err != nil {
		return nil, err
	}
	return EmitRequest(to, req)
}

// ParseRequest decodes a body in the given protocol, filling in the facts the
// wire format leaves outside the body.
func ParseRequest(from gateway.Protocol, facts Facts, body []byte) (Request, error) {
	if from != gateway.ProtocolGemini && (facts.Model != "" || facts.Stream) {
		return Request{}, unsupported("request facts for a protocol that states them in the body")
	}
	switch from {
	case gateway.ProtocolChat:
		return parseChat(body)
	case gateway.ProtocolMessages:
		return parseMessages(body)
	case gateway.ProtocolResponses:
		return parseResponses(body)
	case gateway.ProtocolGemini:
		return parseGemini(body, facts)
	default:
		return Request{}, unsupported("request source protocol")
	}
}

// EmitRequest encodes the neutral request in the given protocol.
func EmitRequest(to gateway.Protocol, req Request) ([]byte, error) {
	if err := req.CheckTarget(to); err != nil {
		return nil, err
	}
	if err := checkToolFlow(req.Messages); err != nil {
		return nil, err
	}
	if err := checkTrailingAssistant(req.Messages); err != nil {
		return nil, err
	}
	if req.Reasoning {
		return nil, unsupported("reasoning settings have no equivalent")
	}
	switch to {
	case gateway.ProtocolChat:
		return emitChat(req)
	case gateway.ProtocolMessages:
		return emitMessages(req)
	case gateway.ProtocolResponses:
		return emitResponses(req)
	case gateway.ProtocolGemini:
		return emitGemini(req)
	default:
		return nil, unsupported("request target protocol")
	}
}

// ConvertResponse rewrites a non-streaming reply between protocols.
func ConvertResponse(from, to gateway.Protocol, body []byte) ([]byte, error) {
	if from == to {
		return body, nil
	}
	resp, err := ParseResponse(from, body)
	if err != nil {
		return nil, err
	}
	return EmitResponse(to, resp)
}

// ParseResponse decodes a reply in the given protocol.
func ParseResponse(from gateway.Protocol, body []byte) (Response, error) {
	var resp Response
	var err error
	switch from {
	case gateway.ProtocolChat:
		resp, err = parseChatResponse(body)
	case gateway.ProtocolMessages:
		resp, err = parseMessagesResponse(body)
	case gateway.ProtocolResponses:
		resp, err = parseResponsesResponse(body)
	case gateway.ProtocolGemini:
		resp, err = parseGeminiResponse(body)
	default:
		return Response{}, unsupported("response source protocol")
	}
	if err != nil {
		return Response{}, err
	}
	if resp.InputTokens < 0 || resp.OutputTokens < 0 || resp.CachedInputTokens < 0 || resp.CacheWriteInputTokens < 0 || resp.ReasoningTokens < 0 ||
		resp.CachedInputTokens > resp.InputTokens || resp.CacheWriteInputTokens > resp.InputTokens-resp.CachedInputTokens || resp.ReasoningTokens > resp.OutputTokens {
		return Response{}, fmt.Errorf("convert: inconsistent token usage")
	}
	return resp, nil
}

// EmitResponse encodes the neutral reply in the given protocol.
func EmitResponse(to gateway.Protocol, resp Response) ([]byte, error) {
	switch to {
	case gateway.ProtocolChat:
		return emitChatResponse(resp)
	case gateway.ProtocolMessages:
		return emitMessagesResponse(resp)
	case gateway.ProtocolResponses:
		return emitResponsesResponse(resp)
	case gateway.ProtocolGemini:
		return emitGeminiResponse(resp)
	default:
		return nil, unsupported("response target protocol")
	}
}

// Unknown request fields may change model behavior, so a cross-protocol
// request rejects them. The field name is reported because it is what the
// caller needs to act on; field values are never echoed.
func decodeRequest(raw []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		if name, ok := unknownField(err); ok {
			return unsupported("unknown field " + name)
		}
		return unsupported("request contains an invalid or unsupported field")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("convert: invalid request JSON")
	}
	return nil
}

// unknownField extracts only the field name from a strict-decoding error, so a
// caller learns which field to remove without the value being echoed back.
func unknownField(err error) (string, bool) {
	const prefix = "json: unknown field "
	msg := err.Error()
	if !strings.HasPrefix(msg, prefix) {
		return "", false
	}
	name := strings.TrimSpace(strings.TrimPrefix(msg, prefix))
	if len(name) < 2 || name[0] != '"' || name[len(name)-1] != '"' {
		return "", false
	}
	name = name[1 : len(name)-1]
	if name == "" || strings.ContainsAny(name, "\"\\") {
		return "", false
	}
	return name, true
}

func isNull(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func object(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{' && json.Valid(raw)
}

func validCall(call ToolCall) bool {
	return call.ID != "" && call.Name != "" && object(call.Args)
}

func toolSchema(tool Tool) json.RawMessage {
	if isNull(tool.Schema) {
		return json.RawMessage(`{"type":"object"}`)
	}
	return tool.Schema
}

func textOutput(parts []Part) (string, error) {
	var text []byte
	for _, part := range parts {
		if part.Type != "text" {
			return "", unsupported("non-text tool output or assistant response")
		}
		text = append(text, part.Text...)
	}
	return string(text), nil
}

// addText keeps the neutral form canonical: an empty text part carries no
// meaning and would otherwise make two equal conversations compare unequal.
func addText(parts []Part, text string) []Part {
	if text == "" {
		return parts
	}
	return append(parts, Part{Type: "text", Text: text})
}

func addSystem(r *Request, parts []Part) error {
	if len(r.Messages) != 0 {
		return unsupported("system instructions after conversation messages")
	}
	text, err := textOutput(parts)
	if err != nil {
		return err
	}
	if r.System != "" && text != "" {
		r.System += "\n\n"
	}
	r.System += text
	return nil
}

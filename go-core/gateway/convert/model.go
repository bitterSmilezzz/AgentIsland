package convert

import (
	"encoding/json"
	"fmt"

	"agentisland.local/core/gateway"
)

// RewriteModel returns the body with its model field set to the resolved name.
//
// An alias or a rule changes the name the client asked for into the name the
// upstream declares. The upstream does not know the alias, so the field has to
// travel; Gemini is the exception, because its model lives in the URL path and
// its body carries none.
//
// This is the only case where a same-protocol request is not passed through
// byte for byte. It is inherent: honouring an alias means changing the one
// field the alias stands for. When the resolved name equals the requested one
// the caller keeps the original bytes and never calls this.
func RewriteModel(protocol gateway.Protocol, body []byte, model string) ([]byte, error) {
	if model == "" {
		return nil, fmt.Errorf("convert: rewrite target model is empty")
	}
	if protocol == gateway.ProtocolGemini {
		// The model is in the path; a body that carried one would already have
		// been refused as disagreeing with the path.
		return body, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("convert: body is not a JSON object")
	}
	encoded, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	fields["model"] = encoded
	out, err := json.Marshal(fields)
	if err != nil {
		return nil, err
	}
	return out, nil
}

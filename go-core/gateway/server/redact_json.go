package server

import (
	"bytes"
	"encoding/json"
	"fmt"

	"agentisland.local/core/redact"
)

var ErrInvalidJSONPayload = fmt.Errorf("server: body must be a JSON object")

// RedactJSON walks a JSON tree and rewrites only string values. Numbers,
// booleans, nulls and keys are never replaced: substituting a placeholder
// into a number would make the request invalid JSON. No raw text is kept.
func RedactJSON(body []byte, r *redact.Redactor) ([]byte, redact.Result, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, redact.Result{}, ErrInvalidJSONPayload
	}
	total := redact.Result{Counts: map[redact.Kind]int{}}
	rewritten := walk(root, r, &total)
	out, err := json.Marshal(rewritten)
	if err != nil {
		return nil, redact.Result{}, err
	}
	return out, total, nil
}

func walk(v any, r *redact.Redactor, total *redact.Result) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = walk(val, r, total)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = walk(val, r, total)
		}
		return out
	case string:
		res := r.Redact(x)
		for k, n := range res.Counts {
			total.Counts[k] += n
		}
		// The spans are the placeholder table: without them the caller can
		// rewrite the request but never restore the reply, and a client would
		// receive [[PHONE_1]] where a number belongs.
		total.Spans = append(total.Spans, res.Spans...)
		return res.Text
	default:
		return v
	}
}

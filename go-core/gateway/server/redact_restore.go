package server

import (
	"bytes"
	"encoding/json"

	"agentisland.local/core/redact"
)

// restorer is a prepared restore step, or nil when nothing needs restoring.
//
// It is resolved once per request before any byte is written: building a
// redactor from the persisted mapping can fail, and discovering that after the
// response header has gone out would leave the client half answered.
type restorer struct {
	redactor *redact.Redactor
}

// Restore rewrites known placeholders back to their original values. A nil
// restorer returns the text unchanged, which is what an unredacted request
// needs: its reply may legitimately contain the [[KIND_N]] shape.
func (r *restorer) Restore(text string) string {
	if r == nil || r.redactor == nil {
		return text
	}
	return r.redactor.Restore(text)
}

// Active reports whether a restore would do anything.
func (r *restorer) Active() bool { return r != nil && r.redactor != nil }

// restorer builds the restore step for one request.
//
// A mapping that cannot be read is a server-side failure, not a client one: the
// reply would reach the client with placeholders and no way to resolve them.
func (s *Server) restorer(needed bool) *restorer {
	if !needed || s.redactions == nil {
		return nil
	}
	redactor := redact.New(redact.Config{Policies: s.cfg.Redaction.Policies})
	mapping, err := s.redactions.Snapshot()
	if err != nil {
		return nil
	}
	redactor.LoadMapping(mapping)
	return &restorer{redactor: redactor}
}

// restorerFor is the cache-hit variant: a stored answer holds the redacted
// bytes, so it needs the same restore as a fresh reply.
func restorerFor(s *Server, needed bool) *restorer { return s.restorer(needed) }

// placeholdersOf collects the tokens one redaction produced. Masked spans have
// no placeholder and are not restorable by design: masking is lossy.
func placeholdersOf(spans []redact.Match) map[string]string {
	out := map[string]string{}
	for _, span := range spans {
		if span.Placeholder == "" || span.Value == "" {
			continue
		}
		out[span.Placeholder] = span.Value
	}
	return out
}

// restoreBytes rewrites placeholders inside one SSE frame or JSON document.
//
// Only the payload is touched. An SSE frame's framing lines (event:, id:,
// retry:) and the blank line that ends it are copied byte for byte: rewriting
// them would change the shape of the stream, not its content. A frame whose
// data is not JSON is copied unchanged rather than guessed at.
func restoreBytes(frame []byte, restore *restorer) []byte {
	if !restore.Active() || len(frame) == 0 {
		return frame
	}
	if bytes.IndexByte(frame, '[') < 0 {
		// No placeholder can be present without a '['.
		return frame
	}
	var out bytes.Buffer
	out.Grow(len(frame))
	rest := frame
	for len(rest) > 0 {
		newline := bytes.IndexByte(rest, '\n')
		var line []byte
		if newline < 0 {
			line, rest = rest, nil
		} else {
			line, rest = rest[:newline+1], rest[newline+1:]
		}
		prefix, payload, terminator := splitSSELine(line)
		if prefix == nil {
			out.Write(line)
			continue
		}
		out.Write(prefix)
		out.WriteString(restore.Restore(string(payload)))
		out.Write(terminator)
	}
	return out.Bytes()
}

// splitSSELine splits one line into the bytes to keep verbatim and the payload
// to rewrite.
//
// The data: prefix is kept: dropping it would emit a bare JSON line where the
// client expects a field, which is a broken stream rather than a restored one.
func splitSSELine(line []byte) (prefix, payload, terminator []byte) {
	trimmed := line
	var ending []byte
	for len(trimmed) > 0 {
		last := trimmed[len(trimmed)-1]
		if last != '\n' && last != '\r' {
			break
		}
		ending = append([]byte{last}, ending...)
		trimmed = trimmed[:len(trimmed)-1]
	}
	if !bytes.HasPrefix(trimmed, []byte("data:")) {
		return nil, nil, nil
	}
	if !json.Valid(trimmed[len("data:"):]) {
		// A data line that is not JSON is copied unchanged: rewriting it would
		// turn the restore into a blind string replacement across the protocol.
		return nil, nil, nil
	}
	body := trimmed[len("data:"):]
	if len(body) > 0 && body[0] == ' ' {
		return trimmed[:len("data:")+1], body[1:], ending
	}
	return trimmed[:len("data:")], body, ending
}

// restoreJSON rewrites placeholders in a whole JSON answer.
//
// Only string values are restored, mirroring the outbound rule: substituting a
// placeholder back into a number or a key would produce JSON the client did not
// ask for. A body that is not valid JSON is returned unchanged, because a parse
// failure here must not turn a good answer into an error.
func restoreJSON(body []byte, restore *restorer) []byte {
	if !restore.Active() || bytes.IndexByte(body, '[') < 0 {
		return body
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return body
	}
	out, err := json.Marshal(restoreValue(root, restore))
	if err != nil {
		return body
	}
	return out
}

func restoreValue(v any, restore *restorer) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = restoreValue(val, restore)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = restoreValue(val, restore)
		}
		return out
	case string:
		// One pass covers both shapes a reply has: a plain sentence, and a field
		// that quotes the request as JSON text. The quoted case needs no second
		// parser here: the value substituted back in is already a plain string,
		// and json.Marshal re-escapes it along with the rest of the answer.
		return restore.Restore(x)
	default:
		return v
	}
}

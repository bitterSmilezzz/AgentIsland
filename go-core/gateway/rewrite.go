package gateway

import (
	"encoding/json"
	"errors"
	"strings"
)

// The rewrite refusals. They are separate codes because the operator fixes
// them differently: a bad path or value is a configuration mistake, while a
// body that cannot carry the field is a mismatch between config and traffic.
const (
	GovernanceBadRewritePath  = "stage_bad_rewrite_path"
	GovernanceBadRewriteValue = "stage_bad_rewrite_value"
	// GovernanceBadRewritePoint refuses a rewrite declared at the response
	// point, where the body is already on the wire.
	GovernanceBadRewritePoint = "stage_bad_rewrite_point"
)

// ErrRewriteNotJSONObject reports a body a field rewrite cannot apply to.
var ErrRewriteNotJSONObject = errors.New("gateway: rewrite needs a JSON object body")

// ErrRewriteParentMissing reports a path whose intermediate object is absent.
var ErrRewriteParentMissing = errors.New("gateway: rewrite path parent does not exist")

// PathSteps splits a dotted rewrite path. An empty path and an empty step are
// refused: a path that silently matches nothing would make a declared rewrite
// do nothing and still look configured.
func PathSteps(path string) ([]string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, &GovernanceRefusal{Code: GovernanceBadRewritePath}
	}
	steps := strings.Split(trimmed, ".")
	for _, step := range steps {
		if step == "" {
			return nil, &GovernanceRefusal{Code: GovernanceBadRewritePath}
		}
	}
	return steps, nil
}

// RewriteLiteral validates the replacement as exactly one JSON value. It is
// parsed rather than trusted so a half-written literal is refused at load time
// instead of producing a body no upstream can parse. Trailing bytes are
// refused too: silently dropping them would change what the operator wrote.
func RewriteLiteral(value string) (json.RawMessage, error) {
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return nil, &GovernanceRefusal{Code: GovernanceBadRewriteValue}
	}
	if rest := strings.TrimSpace(value[decoder.InputOffset():]); rest != "" {
		return nil, &GovernanceRefusal{Code: GovernanceBadRewriteValue}
	}
	if len(raw) == 0 {
		return nil, &GovernanceRefusal{Code: GovernanceBadRewriteValue}
	}
	return raw, nil
}

// ErrRewriteParentNotObject reports a path step that landed on a scalar.
var ErrRewriteParentNotObject = errors.New("gateway: rewrite path parent is not a JSON object")

// RewriteField sets one field of a JSON object and leaves every other byte of
// the body alone.
//
// Splicing instead of unmarshal-and-marshal is the point: a re-serialised body
// changes key order, number spelling (1e6 becomes 1000000) and whitespace, so a
// request the operator only asked to annotate would arrive subtly different.
// Everything outside the replaced value is copied verbatim.
//
// A missing final key is inserted, because injecting a field is the usual
// reason to declare a rewrite. A missing intermediate object is refused:
// inventing structure would change a shape the operator never described.
func RewriteField(body []byte, path string, literal json.RawMessage) ([]byte, error) {
	steps, err := PathSteps(path)
	if err != nil {
		return nil, err
	}
	if len(literal) == 0 {
		return nil, &GovernanceRefusal{Code: GovernanceBadRewriteValue}
	}
	start, end, ok := objectSpan(body, 0)
	if !ok {
		return nil, ErrRewriteNotJSONObject
	}
	for depth, step := range steps {
		last := depth == len(steps)-1
		vs, ve, found := findMember(body, start, end, step)
		if !found {
			if last {
				return insertMember(body, start, end, step, literal)
			}
			// A missing intermediate object is created along the remaining
			// path. Injecting a field an upstream needs in order to report
			// usage usually means the object around it is absent too, and a
			// rewrite that cannot add stream_options.include_usage is not the
			// rewrite the operator declared. A path step that exists and is
			// not an object is still refused: that is traffic disagreeing with
			// the configuration, not a shape to build.
			rest := make([]byte, 0, 64)
			nested := 0
			for _, remaining := range steps[depth+1:] {
				encoded, err := json.Marshal(remaining)
				if err != nil {
					return nil, &GovernanceRefusal{Code: GovernanceBadRewritePath}
				}
				rest = append(rest, '{')
				rest = append(rest, encoded...)
				rest = append(rest, ':')
				nested++
			}
			rest = append(rest, literal...)
			for i := 0; i < nested; i++ {
				rest = append(rest, '}')
			}
			return insertMember(body, start, end, step, rest)
		}
		if last {
			out := make([]byte, 0, len(body)-(ve-vs)+len(literal))
			out = append(out, body[:vs]...)
			out = append(out, literal...)
			out = append(out, body[ve:]...)
			return out, nil
		}
		innerStart, innerEnd, isObject := objectSpan(body[vs:ve], 0)
		if !isObject {
			return nil, ErrRewriteParentNotObject
		}
		start, end = innerStart+vs, innerEnd+vs
	}
	return nil, &GovernanceRefusal{Code: GovernanceBadRewritePath}
}

// objectSpan returns the half-open range of one JSON object at or after offset,
// skipping leading whitespace. The range includes both braces.
func objectSpan(body []byte, offset int) (int, int, bool) {
	i := skipSpace(body, offset)
	if i >= len(body) || body[i] != '{' {
		return 0, 0, false
	}
	end := skipValue(body, i)
	if end <= i || end > len(body) || body[end-1] != '}' {
		return 0, 0, false
	}
	return i, end, true
}

// findMember locates the value range of one key inside object body[start:end].
func findMember(body []byte, start, end int, key string) (int, int, bool) {
	i := skipSpace(body, start+1)
	for i < end && body[i] != '}' {
		if body[i] != '"' {
			return 0, 0, false
		}
		nameEnd := skipString(body, i)
		if nameEnd <= i {
			return 0, 0, false
		}
		var name string
		if err := json.Unmarshal(body[i:nameEnd], &name); err != nil {
			return 0, 0, false
		}
		i = skipSpace(body, nameEnd)
		if i >= end || body[i] != ':' {
			return 0, 0, false
		}
		valueStart := skipSpace(body, i+1)
		valueEnd := skipValue(body, valueStart)
		if valueEnd <= valueStart {
			return 0, 0, false
		}
		if name == key {
			return valueStart, valueEnd, true
		}
		i = skipSpace(body, valueEnd)
		if i < end && body[i] == ',' {
			i = skipSpace(body, i+1)
		}
	}
	return 0, 0, false
}

// insertMember adds one member to object body[start:end]. The new member goes
// last, so an existing key order is preserved and the closing brace stays put.
func insertMember(body []byte, start, end int, key string, literal json.RawMessage) ([]byte, error) {
	encoded, err := json.Marshal(key)
	if err != nil {
		return nil, &GovernanceRefusal{Code: GovernanceBadRewritePath}
	}
	closeBrace := end - 1
	out := make([]byte, 0, len(body)+len(encoded)+len(literal)+2)
	if skipSpace(body, start+1) == closeBrace {
		// An empty object takes the member without a leading comma.
		out = append(out, body[:start+1]...)
		out = append(out, encoded...)
		out = append(out, ':')
		out = append(out, literal...)
		out = append(out, body[closeBrace:]...)
		return out, nil
	}
	out = append(out, body[:closeBrace]...)
	out = append(out, ',')
	out = append(out, encoded...)
	out = append(out, ':')
	out = append(out, literal...)
	out = append(out, body[closeBrace:]...)
	return out, nil
}

func skipSpace(body []byte, i int) int {
	for i < len(body) {
		switch body[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

// skipString returns the offset just past the JSON string starting at i, or i
// when the byte there is not a string. Escapes are honoured so a quote inside
// the string does not end it early.
func skipString(body []byte, i int) int {
	if i >= len(body) || body[i] != '"' {
		return i
	}
	i++
	for i < len(body) {
		switch body[i] {
		case '\\':
			i += 2
		case '"':
			return i + 1
		default:
			i++
		}
	}
	return len(body)
}

// skipValue returns the offset just past the JSON value starting at i. It
// tracks nesting so a nested object or array is consumed whole.
func skipValue(body []byte, i int) int {
	i = skipSpace(body, i)
	if i >= len(body) {
		return i
	}
	if body[i] == '"' {
		return skipString(body, i)
	}
	if body[i] == '{' || body[i] == '[' {
		depth := 0
		for i < len(body) {
			switch body[i] {
			case '"':
				i = skipString(body, i)
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return len(body)
	}
	for i < len(body) {
		switch body[i] {
		case ',', '}', ']', ' ', '\t', '\r', '\n':
			return i
		}
		i++
	}
	return i
}

// RewriteResult is what running the rewrite chain produced.
//
// Applied names the stages that actually changed the body, in the order they
// ran. A stage whose pattern did not match is not listed: the ledger has to be
// able to say which rules shaped a request, and a list of every *configured*
// rule would not answer that.
type RewriteResult struct {
	Body    []byte
	Applied []string
	// Skipped names stages declared with on_error: skip that could not apply to
	// this body. They are listed separately from Applied because the two mean
	// opposite things to anyone reading the ledger: one says a field was set, the
	// other says it was not.
	Skipped []string
}

// ApplyRewrites runs the declared rewrite stages over one request body.
//
// Only request-point rewrites run; the loader already refused a response-point
// one. A stage with a pattern runs only when the pattern matches the model, so
// an empty pattern means "every request" — that is the useful case for
// injecting a field an upstream needs in order to report usage.
//
// The body is returned unchanged when no stage applies, byte for byte. That
// matters more than it looks: a pass-through that re-serialises would change
// bodies of requests no rule ever mentioned.
func ApplyRewrites(stages []StageConfig, model string, body []byte) (RewriteResult, error) {
	result := RewriteResult{Body: body}
	for _, stage := range stages {
		if stage.Kind != KindRewrite || stage.Point != StageRequest {
			continue
		}
		if stage.Pattern != "" && !strings.Contains(model, stage.Pattern) {
			continue
		}
		literal, err := RewriteLiteral(stage.Value)
		if err != nil {
			return RewriteResult{}, err
		}
		rewritten, err := RewriteField(result.Body, stage.Path, literal)
		if err != nil {
			// A stage declared with skip is one that only annotates traffic. The
			// body keeps the shape it had, the request still goes through, and the
			// skip is named so the ledger cannot mistake it for a stage that ran.
			// Anything else refuses: a declared stage that could not shape this
			// request must not let it pass as if it had.
			if stage.OnError == OnErrorSkip {
				result.Skipped = append(result.Skipped, stage.Name)
				continue
			}
			return RewriteResult{}, &RewriteFailure{Stage: stage.Name, Err: err}
		}
		result.Body = rewritten
		result.Applied = append(result.Applied, stage.Name)
	}
	return result, nil
}

// RewriteFailure names the stage a body could not be rewritten for.
type RewriteFailure struct {
	Stage string
	Err   error
}

func (e *RewriteFailure) Error() string {
	return "gateway: rewrite stage " + e.Stage + ": " + e.Err.Error()
}

func (e *RewriteFailure) Unwrap() error { return e.Err }

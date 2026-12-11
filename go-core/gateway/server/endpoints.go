package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/convert"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/redact"
)

// MaxBinaryReply bounds a binary endpoint answer. Like MaxBody it is checked
// before a single byte reaches the client: a truncated image or speech file
// would be worse than a clean refusal.
const MaxBinaryReply = 32 << 20

// handleEndpoint serves one declared endpoint family. A family this build does
// not implement still gets a handler, so a known path answers with its reason
// instead of falling through to a 404 that looks like a client typo.
func (s *Server) handleEndpoint(ep gateway.EndpointSpec) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.serveEndpoint(w, r, ep)
	}
}

// endpointRequest is one endpoint call after its bytes have been read and made
// safe to send. The JSON and multipart families differ in how the bytes are
// produced, not in what happens next: the same governance, route, budget,
// ledger, redaction and restore rules apply to both, which is the point of
// reducing the two to one value here.
type endpointRequest struct {
	// Body is what goes upstream.
	Body []byte
	// ContentType is what the upstream is told the body is. A multipart body
	// keeps a boundary, and the upstream cannot read it without that value.
	ContentType string
	// Model is the model the client asked for.
	Model string
	// OriginalBytes is the size of the request as it arrived, used for the
	// governance ceiling: a stage's declared limit is about what the client
	// sent, not about how much the gateway added while re-serialising.
	OriginalBytes int
	// Placeholders is the mapping this request produced.
	Placeholders map[string]string
}

// serveEndpoint is the endpoint ingress. It shares the gateway's auth, token,
// governance, route and ledger rules with the conversation ingress, but it does
// not convert protocols: every declared family is OpenAI-shaped, and an
// upstream that does not speak that shape is refused by name.
func (s *Server) serveEndpoint(w http.ResponseWriter, r *http.Request, ep gateway.EndpointSpec) {
	token, ok := s.auth(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !ep.Supported {
		http.Error(w, ep.Reason, http.StatusNotImplemented)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, ep.MaxRequest+1))
	if err != nil || int64(len(body)) > ep.MaxRequest {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	// A multipart body without a boundary cannot be parsed, and saying so here
	// keeps the refusal honest instead of reporting a missing model field.
	if ep.Request == gateway.EndpointShapeMultipart {
		if _, ok := multipartBoundary(r.Header.Get("Content-Type")); !ok {
			http.Error(w, string(ErrMultipartBoundary), http.StatusBadRequest)
			return
		}
	}
	// The reply shape is decided before anything is sent, because a request
	// whose reply this build cannot classify can only be mangled or refused
	// after the upstream has already done and billed the work.
	var format string
	if ep.Request == gateway.EndpointShapeMultipart {
		format, _ = multipartTextPart(body, r.Header.Get("Content-Type"), ep.ReplyFormatField)
	} else {
		format = jsonStringField(body, ep.ReplyFormatField)
	}
	replyShape, ok := ep.ReplyShapeFor(format)
	if !ok {
		http.Error(w, "unsupported response_format", http.StatusBadRequest)
		return
	}
	requested, request, status, message := s.prepareEndpointRequest(body, r, ep)
	if status != 0 {
		http.Error(w, message, status)
		return
	}
	// Endpoint bodies are not conversation bodies: RequestFacts would read chat
	// fields that are not there. Only the local clock is a fact we really have;
	// a rule that needs another fact never matches instead of matching by guess.
	facts := gateway.Facts{}
	if minutes, ok := localMinutes(s.now()); ok {
		facts.LocalMinutes = &minutes
	}
	decision, ok := s.governRequest(w, requested, request.OriginalBytes)
	if !ok {
		return
	}
	resolved := s.router.Resolve(requested, facts)
	if resolved.Unrouted {
		http.Error(w, "model not allowed", http.StatusForbidden)
		return
	}
	claim, allowed, reason := s.reserveBudget(token, resolved.Model, r.RemoteAddr, budgetEstimate(len(request.Body), maxOutputOf(request.Body)))
	if !allowed {
		status := http.StatusForbidden
		if reason == gateway.TokenBudgetExceeded || reason == gateway.GroupBudgetExceeded || reason == gateway.RouteBudgetExceeded {
			status = http.StatusTooManyRequests
			w.Header().Set("Retry-After", "60")
		} else if reason == budgetLedgerUnavailable {
			status = http.StatusServiceUnavailable
		}
		http.Error(w, reason, status)
		return
	}
	if !claim.Empty() {
		defer s.settleBudget(token, claim)
	}
	model := resolved.Model
	route := s.findRoute(model, token)
	if route == nil {
		http.Error(w, "model not allowed", http.StatusForbidden)
		return
	}
	if model != requested {
		var contentType string
		request.Body, contentType, err = rewriteEndpointModel(request.Body, request.ContentType, ep.Request, model)
		request.ContentType = contentType
		if err != nil {
			http.Error(w, "request body is not a JSON object", http.StatusBadRequest)
			return
		}
	}
	// Governance rewrites are field-level JSON edits, so they run on the body an
	// upstream is about to receive — after the model substitution above, which
	// is itself a rewrite of the same bytes. A multipart or binary body has no
	// fields to set; skipping it is recorded rather than silent, because a stage
	// that never applied must not look like one that did.
	if ep.Request == gateway.EndpointShapeJSON {
		request.Body, ok = s.applyRewrites(w, &decision, model, request.Body)
		if !ok {
			return
		}
	} else if len(s.rewriteStages()) > 0 {
		// Same shape of record as a stage that could not apply: name the stages
		// that were declared and did not run. Two different skip tags for the
		// same fact — "this body cannot carry the field" — would make a reader
		// wonder what distinguishes them.
		for _, stage := range s.rewriteStages() {
			decision.Tags = append(decision.Tags, governanceSkipPrefix+stage.Name)
		}
	}
	// Speech is billed by the characters of the text it synthesizes, and the
	// reply is audio bytes with no envelope to read. The count therefore comes
	// from the request the upstream will parse — after redaction and rewrites,
	// because a placeholder is longer than the value it replaced and the
	// upstream processes the placeholder.
	requestUsage := endpointRequestUsage(ep, request.Body)
	var restore *restorer
	if len(request.Placeholders) > 0 {
		if _, err := s.redactions.Add(request.Placeholders); err != nil {
			http.Error(w, "redaction mapping unavailable", http.StatusServiceUnavailable)
			return
		}
		restore = restoreForRequest(request.Placeholders)
	}
	tried := make(map[string]bool, len(route.Members))
	lastClass, lastStatus := "no_candidate", http.StatusServiceUnavailable
	requestID := s.newRequestID()
	attempts := 0
	for {
		index, member, err := s.selection.pick(route.Model, tried)
		if err != nil {
			code, status := "no_candidate", http.StatusServiceUnavailable
			if attempts > 0 {
				code, status = lastClass, lastStatus
			}
			http.Error(w, code, status)
			return
		}
		attempts++
		up := s.upstream(member.Name)
		if config.ProtocolOf(up) != gateway.ProtocolChat {
			// An endpoint route must declare OpenAI-compatible members. A mixed
			// route is a configuration error, not a reason to try a member that
			// would receive a request shape its protocol never declared.
			s.selection.release(route.Model, index)
			http.Error(w, "endpoint_unsupported_upstream", http.StatusBadGateway)
			return
		}
		// No cache here. An exact-answer cache is keyed by conversation bytes
		// and replays a JSON answer; an image or speech reply is a different
		// kind of value, and semantic reuse is a separate feature with its own
		// failure modes rather than a side effect of adding a route.
		id := ledger.NewID(requestID, fmt.Sprint(attempts))
		started := time.Now()
		if err := s.ledger.WriteIntent(ledger.Intent{ID: id, RequestID: requestID, Attempt: attempts, AtMS: started.UnixMilli(), Token: token, Model: model, Requested: requested, Routing: resolved.Source, Upstream: up.Name, Account: up.Account, Strategy: string(route.Strategy), Tags: decision.Tags, Project: claim.project, GroupID: claim.groupID}); err != nil {
			s.selection.release(route.Model, index)
			http.Error(w, "ledger unavailable", http.StatusServiceUnavailable)
			return
		}
		resp, failure := s.attemptEndpoint(r.Context(), up, ep.UpstreamPath, request.ContentType, request.Body,
			func() { s.selection.dispatched(route.Model, index) },
			func() { s.selection.release(route.Model, index) })
		if failure != nil {
			status := ledger.StatusFailed
			recorded := s.ledger.WriteResult(ledger.Result{ID: id, Status: status, DurationMS: time.Since(started).Milliseconds(), ErrorClass: failure.code}) == nil
			s.selection.observe(route.Model, index, status, failure.code, r.Context().Err() != nil, recorded, nil)
			failure.cool(s, route.Model, index)
			if !failure.retryable || r.Context().Err() != nil {
				http.Error(w, "upstream error", failure.status)
				return
			}
			lastClass, lastStatus = failure.code, failure.status
			tried[member.Name] = true
			continue
		}
		var status ledger.Status
		var errClass string
		var usage map[string]int64
		switch replyShape {
		case gateway.EndpointShapeBinary:
			status, errClass, usage = s.writeBinaryReply(w, resp, ep)
		case gateway.EndpointShapeText:
			status, errClass = s.writeEndpointText(w, resp, ep, restore)
		default:
			status, errClass, usage = s.writeEndpointJSON(w, resp.Body, ep, restore)
		}
		resp.Body.Close()
		usage = mergeUsage(usage, requestUsage)
		result := ledger.Result{ID: id, Status: status, DurationMS: time.Since(started).Milliseconds(), Usage: usage, ErrorClass: errClass}
		recorded := s.ledger.WriteResult(result) == nil
		if !recorded && status == ledger.StatusOK {
			http.Error(w, "ledger write failed", http.StatusInternalServerError)
		}
		s.selection.observe(route.Model, index, status, errClass, r.Context().Err() != nil, recorded, usage)
		if status != ledger.StatusOK && errClass != "" && r.Context().Err() == nil && retryableClass(errClass) {
			if s.selection.failed(route.Model, index, failureThreshold) || errClass == "http_429" {
				s.selection.cooldown(route.Model, index, s.window())
			}
		} else if status == ledger.StatusOK {
			s.selection.recovered(route.Model, index)
		}
		return
	}
}

// prepareEndpointRequest reads the client's bytes into the shape the upstream
// will receive, applying the same outbound redaction the conversation ingress
// applies. It returns a status and message when the request must be refused;
// otherwise status is 0.
//
// The two request shapes share this function so neither can quietly skip
// redaction: a multipart body whose text parts were forwarded verbatim would
// send a prompt upstream in the clear while the JSON path redacted the same
// words.
func (s *Server) prepareEndpointRequest(body []byte, r *http.Request, ep gateway.EndpointSpec) (string, endpointRequest, int, string) {
	requested, wellFormed := endpointModel(body, r.Header.Get("Content-Type"), ep.Request)
	if !wellFormed {
		// A body the family's own shape cannot parse is a malformed request,
		// which is a different answer from a readable body with no model.
		return "", endpointRequest{}, http.StatusBadRequest, "request body is not readable"
	}
	if requested == "" {
		return "", endpointRequest{}, http.StatusBadRequest, "model is required"
	}
	request := endpointRequest{Body: body, Model: requested, OriginalBytes: len(body), ContentType: "application/json"}
	if ep.Request == gateway.EndpointShapeMultipart {
		request.ContentType = r.Header.Get("Content-Type")
	}
	if !s.Config().Redaction.Enabled || r.Header.Get("X-AgentIsland-No-Redact") == "1" {
		return requested, request, 0, ""
	}
	if ep.Request == gateway.EndpointShapeMultipart {
		rewritten, err := rewriteMultipart(request.Body, request.ContentType, s.redactText)
		if err != nil {
			return "", endpointRequest{}, http.StatusBadRequest, err.Error()
		}
		request.Body = rewritten.Body
		request.ContentType = rewritten.ContentType
		request.Placeholders = rewritten.Placeholders
		return requested, request, 0, ""
	}
	s.redactMu.Lock()
	redacted, result, err := RedactJSON(request.Body, s.redact)
	s.redactMu.Unlock()
	if err != nil {
		return "", endpointRequest{}, http.StatusBadRequest, "invalid JSON body"
	}
	request.Body = redacted
	request.Placeholders = placeholdersOf(result.Spans)
	return requested, request, 0, ""
}

// redactText rewrites one text part and reports the placeholders it produced.
// It holds the redactor lock for the span of one part rather than one request:
// the redactor's numbering is shared, and two requests writing the same
// placeholder for different values would corrupt both restores.
func (s *Server) redactText(_, text string) (string, []redact.Match) {
	s.redactMu.Lock()
	result := s.redact.Redact(text)
	s.redactMu.Unlock()
	return result.Text, result.Spans
}

// endpointModel reads the model field of one request in its own shape.
func endpointModel(body []byte, contentType string, shape gateway.EndpointShape) (string, bool) {
	if shape == gateway.EndpointShapeMultipart {
		return multipartTextPart(body, contentType, "model")
	}
	var probe struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &probe) != nil {
		return "", false
	}
	return probe.Model, true
}

// jsonStringField reads one string field of a JSON body. An absent field and an
// empty field are the same answer: the documented default applies to both.
func jsonStringField(body []byte, field string) string {
	if field == "" {
		return ""
	}
	var probe map[string]json.RawMessage
	if json.Unmarshal(body, &probe) != nil {
		return ""
	}
	raw, ok := probe[field]
	if !ok {
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

// rewriteEndpointModel substitutes the resolved model into the request. The
// multipart path rewrites the model field where it sits instead of re-parsing
// the whole body: a re-encode would reorder fields the upstream may care about
// and would have to duplicate the boundary handling.
func rewriteEndpointModel(body []byte, contentType string, shape gateway.EndpointShape, model string) ([]byte, string, error) {
	if shape == gateway.EndpointShapeMultipart {
		rewritten, err := rewriteMultipart(body, contentType, func(field, text string) (string, []redact.Match) {
			if field != "model" {
				return text, nil
			}
			return model, nil
		})
		if err != nil {
			return nil, contentType, err
		}
		// The rebuild does NOT keep the caller's boundary: multipart.NewWriter
		// picks a fresh random one, so the header and the body are a new pair.
		// That is fine as long as the caller takes this returned Content-Type --
		// forwarding the original header with the rebuilt body would give the
		// upstream two boundaries, and every part would be lost.
		return rewritten.Body, rewritten.ContentType, nil
	}
	converted, err := convert.RewriteModel(gateway.ProtocolChat, body, model)
	return converted, contentType, err
}

// endpointURL appends the family's path to a base URL. A base that already
// names the exact endpoint is used as-is, so an operator can pin a provider
// whose path is not the documented default.
func endpointURL(baseURL, suffix string) string {
	trimmed := strings.TrimSuffix(baseURL, "/")
	if strings.HasSuffix(trimmed, suffix) {
		return trimmed
	}
	return trimmed + suffix
}

// attemptEndpoint sends one OpenAI-shaped request. Credentials are resolved
// per attempt and the client's own key is never forwarded. Redirects stay off
// for the same reason as on the conversation path: a 30x would replay the
// credential to a host the config did not name.
func (s *Server) attemptEndpoint(ctx context.Context, up config.Upstream, suffix, contentType string, body []byte, onSend, onAbort func()) (*http.Response, *attemptError) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL(up.BaseURL, suffix), bytes.NewReader(body))
	if err != nil {
		onAbort()
		return nil, &attemptError{code: "request_build", status: http.StatusBadGateway, retryable: true}
	}
	key, err := s.resolve(up.AuthRef)
	if err != nil {
		onAbort()
		return nil, &attemptError{code: "credential_missing", status: http.StatusBadGateway, retryable: true}
	}
	if contentType == "" {
		contentType = "application/json"
	}
	req.Header.Set("Content-Type", contentType)
	authorizeUpstream(req, gateway.ProtocolChat, key)
	if onSend != nil {
		onSend()
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, &attemptError{code: "upstream_connection", status: http.StatusBadGateway, retryable: ctx.Err() == nil, dial: true}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &attemptError{
			code: fmt.Sprintf("http_%d", resp.StatusCode), status: resp.StatusCode,
			retryable: retryableStatus(resp.StatusCode), dial: true, retryAfter: retryAfter(resp),
		}
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body.Close()
		return nil, &attemptError{code: "unexpected_stream", status: http.StatusBadGateway}
	}
	return resp, nil
}

// writeEndpointJSON buffers the whole JSON answer before writing a header, so
// a malformed or oversized upstream body is a clean 502 rather than a partial
// success. Usage is read from the upstream bytes before any restore rewrites
// them: what was billed is not what was displayed.
func (s *Server) writeEndpointJSON(w http.ResponseWriter, body io.Reader, ep gateway.EndpointSpec, restore *restorer) (ledger.Status, string, map[string]int64) {
	raw, err := io.ReadAll(io.LimitReader(body, ep.MaxReply+1))
	if err != nil || int64(len(raw)) > ep.MaxReply {
		http.Error(w, "upstream reply too large or unreadable", http.StatusBadGateway)
		return ledger.StatusFailed, "upstream_body", nil
	}
	if !json.Valid(raw) {
		http.Error(w, "upstream reply is not JSON", http.StatusBadGateway)
		return ledger.StatusFailed, "invalid_json_reply", nil
	}
	usage := usageMap(convert.EndpointUsageOf(ep.Usage, raw))
	sent := raw
	if restore.Active() {
		sent = restoreJSON(raw, restore)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(sent); err != nil {
		return ledger.StatusInterrupted, "body_write", usage
	}
	return ledger.StatusOK, "", usage
}

// writeEndpointText forwards a plain-text answer, which is a documented reply
// shape for audio transcriptions and translations: with response_format=text
// the upstream answers the words themselves, not a JSON envelope. Recording no
// usage here is the shape's fact, not a measurement of zero.
func (s *Server) writeEndpointText(w http.ResponseWriter, resp *http.Response, ep gateway.EndpointSpec, restore *restorer) (ledger.Status, string) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, ep.MaxReply+1))
	if err != nil || int64(len(raw)) > ep.MaxReply {
		http.Error(w, "upstream reply too large or unreadable", http.StatusBadGateway)
		return ledger.StatusFailed, "upstream_body"
	}
	sent := raw
	if restore.Active() {
		sent = []byte(restore.Restore(string(raw)))
	}
	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(sent)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(sent); err != nil {
		return ledger.StatusInterrupted, "body_write"
	}
	return ledger.StatusOK, ""
}

// writeBinaryReply forwards speech bytes unchanged. It records no token usage:
// this reply shape has no usage envelope, and writing zero would claim a
// measurement nobody made.
func (s *Server) writeBinaryReply(w http.ResponseWriter, resp *http.Response, ep gateway.EndpointSpec) (ledger.Status, string, map[string]int64) {
	limit := int64(MaxBinaryReply)
	if ep.MaxReply > 0 && ep.MaxReply < limit {
		limit = ep.MaxReply
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(raw)) > limit {
		http.Error(w, "upstream reply too large or unreadable", http.StatusBadGateway)
		return ledger.StatusFailed, "upstream_body", nil
	}
	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(raw); err != nil {
		return ledger.StatusInterrupted, "body_write", nil
	}
	return ledger.StatusOK, "", nil
}

// endpointRequestUsage reads the accounting a request itself states. Only the
// character kind does: a speech reply is audio bytes, so the text length in the
// request is the only measurable quantity, and it is what speech is billed by.
//
// An absent or non-string input is reported as no reading rather than as zero:
// a malformed request is refused later by the upstream, and inventing a count
// would put a made-up number in the ledger.
func endpointRequestUsage(ep gateway.EndpointSpec, body []byte) map[string]int64 {
	if ep.Usage != gateway.EndpointUsageCharacters {
		return nil
	}
	var in struct {
		Input *string `json:"input"`
	}
	if json.Unmarshal(body, &in) != nil || in.Input == nil {
		return nil
	}
	// Characters, not bytes: the unit a speech price is quoted in is the
	// character, and counting bytes would overcharge every non-ASCII text.
	return map[string]int64{"characters": int64(utf8.RuneCountInString(*in.Input))}
}

// mergeUsage adds the request-side reading to the reply-side one. Both are
// partial facts about the same request, so neither may overwrite the other: a
// reply that reported tokens and a request that stated characters describe one
// bill.
func mergeUsage(reply, request map[string]int64) map[string]int64 {
	if len(request) == 0 {
		return reply
	}
	out := make(map[string]int64, len(reply)+len(request))
	for key, value := range reply {
		out[key] = value
	}
	for key, value := range request {
		out[key] += value
	}
	return out
}

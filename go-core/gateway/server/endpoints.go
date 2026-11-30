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

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/convert"
	"agentisland.local/core/gateway/ledger"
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
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil || len(body) > MaxBody {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	var probe struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &probe) != nil || probe.Model == "" {
		http.Error(w, "model is required", http.StatusBadRequest)
		return
	}
	requested := probe.Model
	// Endpoint bodies are not conversation bodies: RequestFacts would read chat
	// fields that are not there. Only the local clock is a fact we really have;
	// a rule that needs another fact never matches instead of matching by guess.
	facts := gateway.Facts{}
	if minutes, ok := localMinutes(s.now()); ok {
		facts.LocalMinutes = &minutes
	}
	if denied, stage := s.govern(gateway.StageRequest, requested, len(body)); denied {
		http.Error(w, "refused by governance stage "+stage, http.StatusForbidden)
		return
	}
	resolved := s.router.Resolve(requested, facts)
	if resolved.Unrouted {
		http.Error(w, "model not allowed", http.StatusForbidden)
		return
	}
	claim, allowed, reason := s.reserveBudget(token, resolved.Model, r.RemoteAddr, budgetEstimate(len(body), maxOutputOf(body)))
	if !allowed {
		status := http.StatusForbidden
		if reason == gateway.TokenBudgetExceeded {
			status = http.StatusTooManyRequests
			w.Header().Set("Retry-After", "60")
		}
		http.Error(w, reason, status)
		return
	}
	if claim.Tokens != 0 {
		defer s.settleBudget(token, claim)
	}
	model := resolved.Model
	route := s.findRoute(model, token)
	if route == nil {
		http.Error(w, "model not allowed", http.StatusForbidden)
		return
	}
	if model != requested {
		body, err = convert.RewriteModel(gateway.ProtocolChat, body, model)
		if err != nil {
			http.Error(w, "request body is not a JSON object", http.StatusBadRequest)
			return
		}
	}
	tried := make(map[string]bool, len(route.Members))
	lastClass, lastStatus := "no_candidate", http.StatusServiceUnavailable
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
		up := s.upstreams[member.Name]
		if config.ProtocolOf(up) != gateway.ProtocolChat {
			// An endpoint route must declare OpenAI-compatible members. A mixed
			// route is a configuration error, not a reason to try a member that
			// would receive a request shape its protocol never declared.
			s.selection.release(route.Model, index)
			http.Error(w, "endpoint_unsupported_upstream", http.StatusBadGateway)
			return
		}
		payload := body
		var restore *restorer
		if s.cfg.Redaction.Enabled && r.Header.Get("X-AgentIsland-No-Redact") != "1" {
			s.redactMu.Lock()
			redacted, result, err := RedactJSON(payload, s.redact)
			s.redactMu.Unlock()
			if err != nil {
				s.selection.release(route.Model, index)
				http.Error(w, "invalid JSON body", http.StatusBadRequest)
				return
			}
			payload = redacted
			placeholders := placeholdersOf(result.Spans)
			if _, err := s.redactions.Add(placeholders); err != nil {
				s.selection.release(route.Model, index)
				http.Error(w, "redaction mapping unavailable", http.StatusServiceUnavailable)
				return
			}
			restore = restoreForRequest(placeholders)
		}
		// No cache here. An exact-answer cache is keyed by conversation bytes
		// and replays a JSON answer; an image or speech reply is a different
		// kind of value, and semantic reuse is a separate feature with its own
		// failure modes rather than a side effect of adding a route.
		id := ledger.NewID(token, model, s.instance, fmt.Sprint(s.nextSequence()))
		started := time.Now()
		if err := s.ledger.WriteIntent(ledger.Intent{ID: id, AtMS: started.UnixMilli(), Token: token, Model: model, Requested: requested, Routing: resolved.Source, Upstream: up.Name, Strategy: string(route.Strategy)}); err != nil {
			s.selection.release(route.Model, index)
			http.Error(w, "ledger unavailable", http.StatusServiceUnavailable)
			return
		}
		resp, failure := s.attemptEndpoint(r.Context(), up, ep.UpstreamPath, payload,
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
		if ep.Reply == gateway.EndpointShapeBinary {
			status, errClass, usage = s.writeBinaryReply(w, resp)
		} else {
			status, errClass, usage = s.writeEndpointJSON(w, resp.Body, ep, restore)
		}
		resp.Body.Close()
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
func (s *Server) attemptEndpoint(ctx context.Context, up config.Upstream, suffix string, body []byte, onSend, onAbort func()) (*http.Response, *attemptError) {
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
	req.Header.Set("Content-Type", "application/json")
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
	raw, err := io.ReadAll(io.LimitReader(body, MaxBody+1))
	if err != nil || len(raw) > MaxBody {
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

// writeBinaryReply forwards speech bytes unchanged. It records no token
// usage: this reply shape has no usage envelope, and writing zero would
// claim a measurement nobody made.
func (s *Server) writeBinaryReply(w http.ResponseWriter, resp *http.Response) (ledger.Status, string, map[string]int64) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxBinaryReply+1))
	if err != nil || len(raw) > MaxBinaryReply {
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

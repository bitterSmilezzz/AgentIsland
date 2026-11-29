// Package server is the loopback gateway HTTP surface: auth, JSON-aware
// redaction, routing, upstream execution and SSE pass-through.
package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/convert"
	"agentisland.local/core/gateway/ledger"
	"agentisland.local/core/redact"
)

// ErrServerClosed is returned by Serve after a normal Shutdown.
var ErrServerClosed = http.ErrServerClosed

const (
	MaxBody     = 16 << 20
	ConnTimeout = 5 * time.Second
	FirstByte   = 60 * time.Second
	IdleTimeout = 120 * time.Second

	// anthropicVersion is the documented Messages API version header. It is
	// sent on every Messages upstream call; the client's value is not reused.
	anthropicVersion = "2023-06-01"
)

// Server is one running gateway instance.
type Server struct {
	cfg       config.Config
	ledger    *ledger.Ledger
	tokens    map[string]string // hash -> token id
	upstreams map[string]config.Upstream
	resolve   func(ref string) (string, error)
	client    *http.Client
	mu        sync.Mutex
	closed    bool
	ln        net.Listener
	srv       *http.Server
	redact    *redact.Redactor
	// selection owns the per-route strategy state. Its lock only guards
	// computation; no response header or network call happens under it.
	selection *selector
	// sequence disambiguates request ids created in the same millisecond.
	sequence atomic.Uint64
	// instance identifies this process's id space. The ledger outlives the
	// process, so a bare sequence would repeat after a restart and pair one
	// request's result with another request's intent.
	instance string
}

// nextSequence returns a per-process increasing number for request identity.
func (s *Server) nextSequence() uint64 { return s.sequence.Add(1) }

// instanceID is a random per-process token. It is generated once and never
// persisted, so two processes sharing one ledger directory cannot mint the
// same request id even if both restart their sequence at 1.
func instanceID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// A predictable token would defeat the purpose; refuse to run instead
		// of silently colliding.
		panic("server: cannot read randomness for request identity")
	}
	return hex.EncodeToString(b[:])
}

// New builds a server from a validated config. Credentials are resolved by
// the caller (keychain/env) and injected as a getter, never stored here.
func New(cfg config.Config, l *ledger.Ledger, resolve func(ref string) (string, error)) (*Server, error) {
	if err := config.Validate(cfg, nil); err != nil {
		return nil, err
	}
	if resolve == nil {
		return nil, errors.New("server: credential resolver is required")
	}
	if l == nil {
		// Every request records an intent before it goes out; a nil ledger would
		// panic on the first request instead of failing at construction.
		return nil, errors.New("server: ledger is required")
	}
	s := &Server{
		cfg: cfg, ledger: l,
		tokens:    map[string]string{},
		upstreams: map[string]config.Upstream{},
		resolve:   resolve,
		// Redirects are disabled: an outbound request carries a credential,
		// and a 30x would replay it to a host the config did not name.
		client: &http.Client{
			Timeout:       0,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		redact:   redact.New(redact.Config{Policies: cfg.Redaction.Policies}),
		instance: instanceID(),
	}
	for _, t := range cfg.Tokens {
		s.tokens[t.Hash] = t.ID
	}
	for _, u := range cfg.Upstreams {
		if _, err := resolve(u.AuthRef); err != nil {
			return nil, fmt.Errorf("server: credential %s: %w", u.AuthRef, err)
		}
		s.upstreams[u.Name] = u
	}
	selection, err := newSelector(cfg)
	if err != nil {
		return nil, err
	}
	s.selection = selection
	return s, nil
}

// Handler returns the HTTP handler (used directly by tests).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/v1/models", s.handleModels)
	mux.HandleFunc("/v1/chat/completions", s.handleChat)
	mux.HandleFunc("/v1/responses", s.handleResponses)
	mux.HandleFunc("/v1/messages", s.handleMessages)
	mux.HandleFunc("/v1beta/models/", s.handleGemini)
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/healthz" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok", "config_version": s.cfg.SchemaVersion, "ledger_ok": s.ledger != nil,
	})
}

// auth resolves the client token. Gemini SDKs send it in x-goog-api-key
// instead of an Authorization header; both are checked against the same table,
// and the token itself is still never stored. The ?key= query form is not
// accepted, because a credential in a URL ends up in logs and referrers.
func (s *Server) auth(r *http.Request) (string, bool) {
	secret := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		secret = strings.TrimPrefix(h, "Bearer ")
	} else if k := r.Header.Get("x-goog-api-key"); k != "" {
		secret = k
	}
	if secret == "" {
		return "", false
	}
	sum := sha256.Sum256([]byte(secret))
	id, ok := s.tokens["sha256:"+hex.EncodeToString(sum[:])]
	return id, ok
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.auth(r); !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	models := []map[string]string{}
	for _, route := range s.cfg.Routes {
		models = append(models, map[string]string{"id": route.Model, "object": "model"})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": models})
}

// handleChat is the Chat ingress.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, gateway.ProtocolChat, convert.Facts{})
}

// handleResponses is the Responses ingress.
func (s *Server) handleResponses(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, gateway.ProtocolResponses, convert.Facts{})
}

// handleMessages is the Messages ingress.
func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	s.serve(w, r, gateway.ProtocolMessages, convert.Facts{})
}

// handleGemini is the Gemini ingress. Gemini names the model and the streaming
// mode in the path, so both are read from the URL and handed to the converter
// as facts instead of being looked for in the body.
func (s *Server) handleGemini(w http.ResponseWriter, r *http.Request) {
	model, stream, ok := geminiTarget(r.URL.Path)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.serve(w, r, gateway.ProtocolGemini, convert.Facts{Model: model, Stream: stream})
}

// geminiTarget splits the Gemini path into the model and the streaming mode. A
// path that names neither is not a Gemini request.
func geminiTarget(path string) (model string, stream bool, ok bool) {
	const prefix = "/v1beta/models/"
	if !strings.HasPrefix(path, prefix) {
		return "", false, false
	}
	model, method, found := strings.Cut(strings.TrimPrefix(path, prefix), ":")
	if !found || model == "" || strings.Contains(model, "/") {
		return "", false, false
	}
	switch method {
	case "generateContent":
		return model, false, true
	case "streamGenerateContent":
		return model, true, true
	}
	return "", false, false
}

// serve is the shared ingress path: the client protocol decides how the
// request and reply are shaped, the upstream protocol decides where the
// request goes. Conversion happens before redaction and before any header is
// written, so a failure is still a clean local answer.
func (s *Server) serve(w http.ResponseWriter, r *http.Request, from gateway.Protocol, facts convert.Facts) {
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
	body, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil || len(body) > MaxBody {
		http.Error(w, "body too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	var probe struct {
		Model  string `json:"model"`
		Stream bool   `json:"stream"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	// Gemini states the model and the streaming mode in the path. A body that
	// disagrees with the path is a client bug, not a value to pick a winner for.
	if facts.Model != "" {
		if probe.Model != "" && probe.Model != facts.Model {
			http.Error(w, "model disagrees with the request path", http.StatusBadRequest)
			return
		}
		probe.Model, probe.Stream = facts.Model, facts.Stream
	}
	if probe.Model == "" {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	route := s.findRoute(probe.Model, token)
	if route == nil {
		http.Error(w, "model not allowed", http.StatusForbidden)
		return
	}
	// The strategy picks among the declared members; every other part of the
	// request path (protocol, credential, conversion, ledger) still comes from
	// the chosen upstream's own declaration.
	index, member, err := s.selection.pick(route.Model)
	if err != nil {
		http.Error(w, "no candidate available", http.StatusServiceUnavailable)
		return
	}
	up := s.upstreams[member.Name]
	to := config.ProtocolOf(up)
	payload := body
	if from != to {
		payload, err = convert.Convert(from, to, facts, body)
		if err != nil {
			// Nothing left this process: the selection never became a request.
			s.selection.release(route.Model, index)
			http.Error(w, "request is not convertible to upstream protocol", http.StatusBadRequest)
			return
		}
	}
	// The id is unique per request: two requests in the same millisecond would
	// otherwise collide and each line would pair with the other's result.
	id := ledger.NewID(token, probe.Model, s.instance, fmt.Sprint(s.nextSequence()))
	started := time.Now()
	if err := s.ledger.WriteIntent(ledger.Intent{ID: id, AtMS: started.UnixMilli(), Token: token, Model: probe.Model, Upstream: up.Name, Strategy: string(route.Strategy)}); err != nil {
		s.selection.release(route.Model, index)
		http.Error(w, "ledger unavailable", http.StatusServiceUnavailable)
		return
	}
	out := payload
	if s.cfg.Redaction.Enabled && r.Header.Get("X-AgentIsland-No-Redact") != "1" {
		redacted, _, err := RedactJSON(payload, s.redact)
		if err != nil {
			// The intent is already durable and now has no result: it reads as
			// incomplete, which is the honest shape for a locally refused request.
			s.selection.release(route.Model, index)
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
		out = redacted
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	status, errClass, usage := s.forward(ctx, w, up, to, convert.StreamMeta{Model: probe.Model, ID: id}, out, from, probe.Stream,
		func() { s.selection.dispatched(route.Model, index) },
		func() { s.selection.release(route.Model, index) })
	result := ledger.Result{ID: id, Status: status, DurationMS: time.Since(started).Milliseconds(), Usage: usage, ErrorClass: errClass}
	recorded := s.ledger.WriteResult(result) == nil
	if !recorded && !probe.Stream {
		http.Error(w, "ledger write failed", http.StatusInternalServerError)
	}
	// The strategy state follows the request it selected: an outcome the
	// process saw, plus usage only once the ledger holds it. A client that
	// went away is not the upstream's failure.
	clientGone := r.Context().Err() != nil
	s.selection.observe(route.Model, index, status, errClass, clientGone, recorded, usage)
}

func (s *Server) findRoute(model, token string) *config.Route {
	for i := range s.cfg.Routes {
		r := &s.cfg.Routes[i]
		if r.Model != model {
			continue
		}
		for _, t := range s.cfg.Tokens {
			if t.Hash != "" && s.tokens[t.Hash] == token {
				if !allows(t.AllowModels, model) {
					return nil
				}
				if len(r.Members) > 0 {
					return r
				}
			}
		}
	}
	return nil
}

func allows(list []string, model string) bool {
	for _, v := range list {
		if v == "*" || v == model {
			return true
		}
	}
	return false
}

// upstreamPath maps a protocol to the URL the request is sent to. A base URL
// that already names the endpoint is used as-is, so an operator can pin it.
func upstreamPath(protocol gateway.Protocol, baseURL, model string, stream bool) (string, bool) {
	trimmed := strings.TrimSuffix(baseURL, "/")
	if protocol == gateway.ProtocolGemini {
		// Gemini names the model and the streaming mode in the path, and returns
		// a JSON array rather than SSE unless alt=sse is asked for.
		if strings.Contains(trimmed, ":generateContent") || strings.Contains(trimmed, ":streamGenerateContent") {
			return trimmed, true
		}
		if model == "" {
			return "", false
		}
		method, query := "generateContent", ""
		if stream {
			method, query = "streamGenerateContent", "?alt=sse"
		}
		return trimmed + "/models/" + url.PathEscape(model) + ":" + method + query, true
	}
	var suffix string
	switch protocol {
	case gateway.ProtocolChat:
		suffix = "/chat/completions"
	case gateway.ProtocolMessages:
		suffix = "/messages"
	case gateway.ProtocolResponses:
		suffix = "/responses"
	default:
		return "", false
	}
	if strings.HasSuffix(trimmed, suffix) {
		return trimmed, true
	}
	return trimmed + suffix, true
}

// authorizeUpstream sets only the credential header the upstream protocol
// documents. The client's own key is never forwarded, and no key is stored on
// the Server: it is resolved per request.
func authorizeUpstream(req *http.Request, protocol gateway.Protocol, key string) {
	switch protocol {
	case gateway.ProtocolMessages:
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", anthropicVersion)
	case gateway.ProtocolGemini:
		req.Header.Set("x-goog-api-key", key)
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
}

// forward sends to the upstream and copies the response. Native Chat SSE
// passes through verbatim; any unexpected SSE for a non-stream request, and
// any cross-protocol reply, is converted or refused before headers are sent.
func (s *Server) forward(ctx context.Context, w http.ResponseWriter, up config.Upstream, to gateway.Protocol, meta convert.StreamMeta, body []byte, from gateway.Protocol, stream bool, onSend, onAbort func()) (ledger.Status, string, map[string]int64) {
	// Every exit before onSend is a local refusal: the request never left the
	// process, so onAbort drops the pace reservation it was holding.
	endpoint, ok := upstreamPath(to, up.BaseURL, meta.Model, stream)
	if !ok {
		onAbort()
		http.Error(w, "unsupported upstream protocol", http.StatusBadGateway)
		return ledger.StatusFailed, "protocol_unsupported", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		onAbort()
		http.Error(w, "upstream request could not be built", http.StatusBadGateway)
		return ledger.StatusFailed, "request_build", nil
	}
	key, err := s.resolve(up.AuthRef)
	if err != nil {
		// The message names the reference, never the secret.
		onAbort()
		http.Error(w, "upstream credential unavailable", http.StatusBadGateway)
		return ledger.StatusFailed, "credential_missing", nil
	}
	req.Header.Set("Content-Type", "application/json")
	authorizeUpstream(req, to, key)
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	// onSend fires immediately before the request leaves: a credential that
	// did not resolve, or a request that could not be built, never counted.
	if onSend != nil {
		onSend()
	}
	resp, err := s.client.Do(req)
	if err != nil {
		http.Error(w, "upstream connection failed", http.StatusBadGateway)
		return ledger.StatusFailed, "upstream_connection", nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		http.Error(w, "upstream error", resp.StatusCode)
		return ledger.StatusFailed, fmt.Sprintf("http_%d", resp.StatusCode), nil
	}
	ct := resp.Header.Get("Content-Type")
	if stream {
		mediaType, _, _ := mime.ParseMediaType(ct)
		if mediaType != "text/event-stream" {
			http.Error(w, "expected upstream event stream", http.StatusBadGateway)
			return ledger.StatusFailed, "unexpected_stream_content_type", nil
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if from == to {
			return s.copySSE(w, resp.Body, to)
		}
		return s.copyConvertedSSE(w, resp.Body, from, to, meta)
	}
	if strings.Contains(ct, "text/event-stream") {
		http.Error(w, "unexpected streaming reply", http.StatusBadGateway)
		return ledger.StatusFailed, "unexpected_stream", nil
	}
	return s.writeJSON(w, resp.Body, from, to)
}

// writeJSON reads the bounded upstream reply, converts it when the protocols
// differ, and only then writes headers. A malformed or unconvertible upstream
// body is a 502, not a partial success.
func (s *Server) writeJSON(w http.ResponseWriter, body io.Reader, from, to gateway.Protocol) (ledger.Status, string, map[string]int64) {
	raw, err := io.ReadAll(io.LimitReader(body, MaxBody+1))
	if err != nil || len(raw) > MaxBody {
		http.Error(w, "upstream reply too large or unreadable", http.StatusBadGateway)
		return ledger.StatusFailed, "upstream_body", nil
	}
	out := raw
	if from != to {
		out, err = convert.ConvertResponse(to, from, raw)
		if err != nil {
			http.Error(w, "upstream reply is not convertible", http.StatusBadGateway)
			return ledger.StatusFailed, "response_convert", nil
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(out); err != nil {
		return ledger.StatusInterrupted, "body_write", nil
	}
	return ledger.StatusOK, "", nil
}

// Serve starts the loopback listener. A second instance on the same state
// directory is rejected by the caller-supplied single-instance lock.
func (s *Server) Serve() error {
	addr := fmt.Sprintf("%s:%d", s.cfg.Listen.Host, s.cfg.Listen.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.ln = ln
	s.srv = &http.Server{Handler: s.Handler(), ReadHeaderTimeout: ConnTimeout, IdleTimeout: IdleTimeout}
	return s.srv.Serve(ln)
}

// Shutdown stops accepting, drains in-flight requests for up to 30s.
func (s *Server) Shutdown() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	if s.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}

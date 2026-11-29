// Package server is the loopback gateway HTTP surface: auth, JSON-aware
// redaction, routing, upstream execution and SSE pass-through.
package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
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
		redact: redact.New(redact.Config{Policies: cfg.Redaction.Policies}),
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
	up := s.upstreams[route.Members[0]]
	to := config.ProtocolOf(up)
	// A refused streaming pair is refused before the intent record and before
	// the upstream is contacted, so no credential is spent on it.
	if probe.Stream && !streamSupported(from, to) {
		http.Error(w, "streaming is not supported for this protocol pair", http.StatusBadRequest)
		return
	}
	payload := body
	if from != to {
		payload, err = convert.Convert(from, to, facts, body)
		if err != nil {
			http.Error(w, "request is not convertible to upstream protocol", http.StatusBadRequest)
			return
		}
	}
	id := ledger.NewID(token, probe.Model, fmt.Sprint(time.Now().UnixNano()))
	started := time.Now()
	if err := s.ledger.WriteIntent(ledger.Intent{ID: id, AtMS: started.UnixMilli(), Token: token, Model: probe.Model, Upstream: up.Name, Strategy: string(route.Strategy)}); err != nil {
		http.Error(w, "ledger unavailable", http.StatusServiceUnavailable)
		return
	}
	out := payload
	if s.cfg.Redaction.Enabled && r.Header.Get("X-AgentIsland-No-Redact") != "1" {
		redacted, _, err := RedactJSON(payload, s.redact)
		if err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
		out = redacted
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	status, errClass, usage := s.forward(ctx, w, up, to, probe.Model, out, from, probe.Stream)
	result := ledger.Result{ID: id, Status: status, DurationMS: time.Since(started).Milliseconds(), Usage: usage, ErrorClass: errClass}
	if err := s.ledger.WriteResult(result); err != nil {
		if !probe.Stream {
			http.Error(w, "ledger write failed", http.StatusInternalServerError)
		}
	}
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
	default:
		req.Header.Set("Authorization", "Bearer "+key)
	}
}

// forward sends to the upstream and copies the response. Native Chat SSE
// passes through verbatim; any unexpected SSE for a non-stream request, and
// any cross-protocol reply, is converted or refused before headers are sent.
func (s *Server) forward(ctx context.Context, w http.ResponseWriter, up config.Upstream, to gateway.Protocol, model string, body []byte, from gateway.Protocol, stream bool) (ledger.Status, string, map[string]int64) {
	endpoint, ok := upstreamPath(to, up.BaseURL, model, stream)
	if !ok {
		http.Error(w, "unsupported upstream protocol", http.StatusBadGateway)
		return ledger.StatusFailed, "protocol_unsupported", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "upstream request could not be built", http.StatusBadGateway)
		return ledger.StatusFailed, "request_build", nil
	}
	key, err := s.resolve(up.AuthRef)
	if err != nil {
		// The message names the reference, never the secret.
		http.Error(w, "upstream credential unavailable", http.StatusBadGateway)
		return ledger.StatusFailed, "credential_missing", nil
	}
	req.Header.Set("Content-Type", "application/json")
	authorizeUpstream(req, to, key)
	if stream {
		req.Header.Set("Accept", "text/event-stream")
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
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if from == to {
			return s.copySSE(w, resp.Body, to)
		}
		return s.copyConvertedSSE(w, resp.Body, from, to, model)
	}
	if strings.Contains(ct, "text/event-stream") {
		http.Error(w, "unexpected streaming reply", http.StatusBadGateway)
		return ledger.StatusFailed, "unexpected_stream", nil
	}
	return s.writeJSON(w, resp.Body, from, to)
}

// streamSupported reports whether a streaming pair can be served. A stream that
// stays in one protocol is passed through untouched; a translated stream exists
// only between Chat and Messages, the two protocols whose event vocabularies
// map onto each other.
func streamSupported(from, to gateway.Protocol) bool {
	if from == to {
		return true
	}
	switch from {
	case gateway.ProtocolChat, gateway.ProtocolMessages:
		return to == gateway.ProtocolChat || to == gateway.ProtocolMessages
	}
	return false
}

// isTerminalFrame reports the frame that ends a protocol's stream. Gemini has
// none: its stream simply ends.
func isTerminalFrame(protocol gateway.Protocol, line string) bool {
	switch protocol {
	case gateway.ProtocolChat:
		return strings.HasPrefix(line, "data: [DONE]")
	case gateway.ProtocolMessages:
		return strings.HasPrefix(line, "event: message_stop")
	case gateway.ProtocolResponses:
		return strings.HasPrefix(line, "event: response.completed") ||
			strings.HasPrefix(line, "event: response.incomplete") ||
			strings.HasPrefix(line, "event: response.failed")
	}
	return false
}

// copySSE passes same-protocol frames through verbatim, so a proxy that does not
// translate never re-serializes the upstream's events. A stream that ends
// without its terminator is reported as interrupted rather than complete.
func (s *Server) copySSE(w http.ResponseWriter, body io.Reader, protocol gateway.Protocol) (ledger.Status, string, map[string]int64) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	terminal := false
	for sc.Scan() {
		line := sc.Text()
		fmt.Fprintln(w, line)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if isTerminalFrame(protocol, line) {
			// The event is not finished until its blank line, so the client is
			// never handed half a frame.
			terminal = true
		}
		if terminal && line == "" {
			return ledger.StatusOK, "", nil
		}
	}
	if err := sc.Err(); err != nil {
		return ledger.StatusInterrupted, "stream_read", nil
	}
	if terminal {
		return ledger.StatusOK, "", nil
	}
	if protocol == gateway.ProtocolGemini {
		// Gemini ends the stream without a terminator frame.
		return ledger.StatusOK, "", nil
	}
	return ledger.StatusInterrupted, "stream_closed_without_done", nil
}

// copyConvertedSSE translates an upstream event stream frame by frame. Nothing
// is buffered across frames beyond what the writer needs for its own frame
// order, so time to first byte stays the upstream's. A frame that cannot be
// translated ends the client stream with an error event and a failed ledger
// entry: a half-converted stream is never reported as a success.
func (s *Server) copyConvertedSSE(w http.ResponseWriter, body io.Reader, from, to gateway.Protocol, model string) (ledger.Status, string, map[string]int64) {
	// The upstream speaks "to" and the client speaks "from", so the parser
	// reads the upstream protocol and the writer writes the client's.
	parser, err := convert.NewStreamParser(to)
	if err != nil {
		return ledger.StatusFailed, "stream_parser", nil
	}
	writer, err := convert.NewStreamWriter(from, convert.StreamMeta{Model: model})
	if err != nil {
		return ledger.StatusFailed, "stream_writer", nil
	}
	usage := &convert.Usage{}
	flush := func() {
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	writeFrames := func(frames [][]byte) error {
		for _, frame := range frames {
			if _, err := w.Write(frame); err != nil {
				return err
			}
		}
		return nil
	}
	translateErr := readSSE(body, func(payload []byte) error {
		deltas, err := parser.Parse(payload)
		if err != nil {
			return err
		}
		for _, delta := range deltas {
			usage.Merge(delta.Usage)
			frames, err := writer.Write(delta)
			if err != nil {
				return err
			}
			if err := writeFrames(frames); err != nil {
				return err
			}
		}
		flush()
		if parser.Done() {
			return errStreamDone
		}
		return nil
	})
	if translateErr != nil && !errors.Is(translateErr, errStreamDone) {
		// The client is told the stream failed instead of being left with a
		// truncated answer that looks complete.
		_, _ = w.Write(streamErrorFrame(from))
		flush()
		return ledger.StatusFailed, "stream_convert", usageMap(usage)
	}
	if !errors.Is(translateErr, errStreamDone) {
		// The upstream stopped without its terminator. The client stream is left
		// unterminated on purpose: writing the terminator here would claim a
		// complete answer for a truncated one.
		return ledger.StatusInterrupted, "stream_closed_without_done", usageMap(usage)
	}
	frames, err := writer.Close()
	if err != nil {
		_, _ = w.Write(streamErrorFrame(from))
		flush()
		return ledger.StatusFailed, "stream_close", usageMap(usage)
	}
	if err := writeFrames(frames); err != nil {
		return ledger.StatusInterrupted, "stream_write", usageMap(usage)
	}
	flush()
	return ledger.StatusOK, "", usageMap(usage)
}

// errStreamDone unwinds readSSE once the terminal frame has been translated.
var errStreamDone = errors.New("stream done")

// readSSE calls fn once per event with its data payload. The event name is not
// passed on because every supported protocol states its type inside the payload.
func readSSE(body io.Reader, fn func(payload []byte) error) error {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var data []string
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if len(data) > 0 {
				if err := fn([]byte(strings.Join(data, "\n"))); err != nil {
					return err
				}
				data = data[:0]
			}
			continue
		}
		if rest, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(rest, " "))
		}
	}
	if len(data) > 0 {
		if err := fn([]byte(strings.Join(data, "\n"))); err != nil {
			return err
		}
	}
	return sc.Err()
}

// streamErrorFrame is the protocol's own error event. The message names no
// upstream data, because the client is not the place to leak it.
func streamErrorFrame(protocol gateway.Protocol) []byte {
	const message = "the upstream stream could not be converted"
	if protocol == gateway.ProtocolMessages {
		return []byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"" + message + "\"}}\n\n")
	}
	return []byte("data: {\"error\":{\"message\":\"" + message + "\",\"type\":\"upstream_error\"}}\n\n")
}

// usageMap records what the stream reported. A stream that never reported usage
// records nothing, so "unknown" stays distinguishable from zero.
func usageMap(usage *convert.Usage) map[string]int64 {
	if usage == nil || (usage.InputTokens == 0 && usage.OutputTokens == 0) {
		return nil
	}
	out := map[string]int64{"input": int64(usage.InputTokens), "output": int64(usage.OutputTokens)}
	if usage.CachedInputTokens != 0 {
		out["cached_input"] = int64(usage.CachedInputTokens)
	}
	if usage.ReasoningTokens != 0 {
		out["reasoning"] = int64(usage.ReasoningTokens)
	}
	return out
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

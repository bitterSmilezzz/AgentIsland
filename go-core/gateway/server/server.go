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
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"agentisland.local/core/gateway/config"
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
)

// Server is one running gateway instance.
type Server struct {
	cfg       config.Config
	ledger    *ledger.Ledger
	tokens    map[string]string // hash -> token id
	upstreams map[string]config.Upstream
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
	s := &Server{
		cfg: cfg, ledger: l,
		tokens:    map[string]string{},
		upstreams: map[string]config.Upstream{},
		client:    &http.Client{Timeout: 0},
		redact:    redact.New(redact.Config{Policies: cfg.Redaction.Policies}),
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

func (s *Server) auth(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return "", false
	}
	sum := sha256.Sum256([]byte(strings.TrimPrefix(h, "Bearer ")))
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

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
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
	if err := json.Unmarshal(body, &probe); err != nil || probe.Model == "" {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	route := s.findRoute(probe.Model, token)
	if route == nil {
		http.Error(w, "model not allowed", http.StatusForbidden)
		return
	}
	up := s.upstreams[route.Members[0]]
	id := ledger.NewID(token, probe.Model, fmt.Sprint(time.Now().UnixNano()))
	started := time.Now()
	if err := s.ledger.WriteIntent(ledger.Intent{ID: id, AtMS: started.UnixMilli(), Token: token, Model: probe.Model, Upstream: up.Name, Strategy: string(route.Strategy)}); err != nil {
		http.Error(w, "ledger unavailable", http.StatusServiceUnavailable)
		return
	}
	var out []byte
	if s.cfg.Redaction.Enabled && r.Header.Get("X-AgentIsland-No-Redact") != "1" {
		redacted, res, err := RedactJSON(body, s.redact)
		if err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
		out = redacted
		_ = res.Counts
	} else {
		out = body
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	status, errClass, usage := s.forward(ctx, w, up, out, probe.Stream)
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

// forward sends to the upstream and copies the response. In streaming mode
// it passes SSE frames through verbatim, preserving [DONE] and error events.
func (s *Server) forward(ctx context.Context, w http.ResponseWriter, up config.Upstream, body []byte, stream bool) (ledger.Status, string, map[string]int64) {
	endpoint := strings.TrimSuffix(up.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ledger.StatusFailed, "request_build", nil
	}
	req.Header.Set("Content-Type", "application/json")
	if stream {
		req.Header.Set("Accept", "text/event-stream")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return ledger.StatusFailed, "upstream_connection", nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		http.Error(w, "upstream error", resp.StatusCode)
		return ledger.StatusFailed, fmt.Sprintf("http_%d", resp.StatusCode), nil
	}
	ct := resp.Header.Get("Content-Type")
	if stream || strings.Contains(ct, "text/event-stream") {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			fmt.Fprintln(w, line)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if strings.HasPrefix(line, "data: [DONE]") {
				return ledger.StatusOK, "", nil
			}
		}
		if err := sc.Err(); err != nil {
			return ledger.StatusInterrupted, "stream_read", nil
		}
		return ledger.StatusInterrupted, "stream_closed_without_done", nil
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, resp.Body); err != nil {
		return ledger.StatusInterrupted, "body_copy", nil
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

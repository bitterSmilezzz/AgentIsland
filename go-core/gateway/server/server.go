// Package server is the loopback gateway HTTP surface: auth, JSON-aware
// redaction, routing, upstream execution and SSE pass-through.
package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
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
	"agentisland.local/core/gateway/redactstore"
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

// upstreamTransport is the only transport the gateway sends credentials over.
//
// Two properties are load-bearing and must not be relaxed:
//   - TLS 1.2 is the floor. A weaker handshake is refused by the client, so a
//     misconfigured or downgraded upstream fails loudly instead of quietly
//     accepting plaintext-equivalent crypto.
//   - Proxy is taken from the environment, which is the operator's own setting;
//     we do not disable it, because a corporate egress proxy is a legitimate
//     deployment and silently bypassing it would break that user.
//
// The zero http.Transport also gives connection pooling and keep-alive, so this
// is not a per-request allocation.
func upstreamTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return transport
}

// Server is one running gateway instance.
type Server struct {
	cfg    config.Config
	ledger *ledger.Ledger
	tokens map[string]string // hash -> token id
	// policies holds each token's four limits. Used stays 0 here: the spend is
	// read from the ledger per request, never cached in a counter that could
	// drift from what was actually recorded.
	policies  map[string]gateway.TokenPolicy
	upstreams map[string]config.Upstream
	resolve   func(ref string) (string, error)
	client    *http.Client
	// retryWait performs the pre-retry wait. It is a field so a gate can assert
	// the decision without spending real seconds; nil means a real sleep.
	retryWait  func(time.Duration)
	mu         sync.Mutex
	closed     bool
	srv        *http.Server
	redactMu   sync.Mutex
	redact     *redact.Redactor
	redactions *redactstore.Store // sealed archive, never used to restore HTTP replies
	// selection owns the per-route strategy state. Its lock only guards
	// computation; no response header or network call happens under it.
	selection *selector
	// sequence disambiguates request ids created in the same millisecond.
	sequence atomic.Uint64
	// instance identifies this process's id space. The ledger outlives the
	// process, so a bare sequence would repeat after a restart and pair one
	// request's result with another request's intent.
	instance string
	// cooldownWindow is how long a member is skipped after a retryable failure;
	// zero means the package default. now is the injected clock cooldown windows
	// are measured with, so tests never sleep.
	cooldownWindow time.Duration
	now            func() time.Time
	// router turns the requested model into the declared one. It is pure, so it
	// needs no locking and no per-request state.
	router *gateway.Resolver
	// stages is the validated governance list. Empty when the plane is off.
	stages []gateway.StageConfig
	// cache is nil when the cache is off; a nil cache is a miss, not a store.
	cache *gateway.Cache
	// reservations holds the in-flight budget claims. Two requests that arrive
	// together must not both pass a budget checked only against the ledger.
	budgetMu     sync.Mutex
	reservations *gateway.ReservationLedger
	// groupBudgets holds the shared allowance of each declared group, and
	// groupReservations holds their in-flight claims. They live apart from the
	// token's own reservation so a group scope can never collide with a token
	// id and a group's hold is settled on its own schedule.
	groupBudgets      map[string]uint64
	groupReservations *gateway.ReservationLedger
	routeBudgets      map[string]uint64
	routeReservations *gateway.ReservationLedger
}

// localMinutes returns the local time as minutes from midnight. The routing
// layer does not read the clock, so the caller supplies the reading.
func localMinutes(now time.Time) (uint16, bool) {
	if now.IsZero() {
		return 0, false
	}
	minutes := now.Hour()*60 + now.Minute()
	return uint16(minutes), true
}

// Config returns the configuration this server is running. It is a copy: a
// caller that could mutate the live config would bypass ApplyConfig and the
// cache invalidation that goes with it.
func (s *Server) Config() config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *Server) upstream(name string) config.Upstream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upstreams[name]
}

// ApplyConfig replaces the configuration this server runs with.
//
// What it can change while running: the upstream table, the token policies and
// the cache revision. What it refuses: a route or member change.
//
// The selector holds per-member runtime state — rounds, issued counts,
// cooldowns, consecutive failures — and rebuilding it would silently reset all
// of that, so a health window the operator just earned would vanish. Replacing
// the whole server is the honest answer for a routing change.
func (s *Server) ApplyConfig(cfg config.Config) error {
	if err := config.Validate(cfg, nil); err != nil {
		return err
	}
	s.mu.Lock()
	current := s.cfg
	s.mu.Unlock()
	if !sameRouting(current, cfg) {
		return ErrRoutingRequiresRestart
	}
	// New refuses an upstream whose credential cannot be resolved; a hot apply
	// must hold the same bar, or the server would accept a config that fails on
	// the first request through that upstream.
	upstreams := make(map[string]config.Upstream, len(cfg.Upstreams))
	for _, u := range cfg.Upstreams {
		if _, err := s.resolve(u.AuthRef); err != nil {
			return fmt.Errorf("server: credential %s: %w", u.Name, err)
		}
		upstreams[u.Name] = u
	}
	// s.tokens is the authentication table, not a cache of the policies: New
	// builds it once and auth() never reads cfg. A hot apply that rebuilt only
	// the policies would keep accepting a secret whose hash the operator just
	// removed, and would never authenticate the one that replaced it — so
	// revocation would look like it worked while the revoked secret stayed live.
	policies := make(map[string]gateway.TokenPolicy, len(cfg.Tokens))
	tokens := make(map[string]string, len(cfg.Tokens))
	for _, tk := range cfg.Tokens {
		policy, err := tk.Policy(0)
		if err != nil {
			return err
		}
		policies[tk.ID] = policy
		tokens[tk.Hash] = tk.ID
	}
	s.mu.Lock()
	s.cfg = cfg
	s.upstreams = upstreams
	s.policies = policies
	s.tokens = tokens
	s.groupBudgets = groupBudgetTable(cfg)
	s.routeBudgets = routeBudgetTable(cfg)
	s.mu.Unlock()
	if s.cache != nil {
		s.cache.InvalidateRevision(config.Revision(cfg))
	}
	return nil
}

// ErrRoutingRequiresRestart reports a configuration whose routes or members
// differ from the running one: those live in the selector, which carries
// runtime state that must not be rebuilt silently.
var ErrRoutingRequiresRestart = errors.New("server: a route or member change requires a restart")

// sameRouting compares what the selector was built from: the route list, each
// route's strategy and its member order, and the declared upstream names.
func sameRouting(current, next config.Config) bool {
	if len(current.Upstreams) != len(next.Upstreams) || len(current.Routes) != len(next.Routes) {
		return false
	}
	for i, u := range current.Upstreams {
		if u.Name != next.Upstreams[i].Name {
			return false
		}
	}
	for i, r := range current.Routes {
		n := next.Routes[i]
		if r.Model != n.Model || r.Strategy != n.Strategy || len(r.Members) != len(n.Members) {
			return false
		}
		for j := range r.Members {
			if r.Members[j] != n.Members[j] {
				return false
			}
		}
	}
	return true
}

// UseRedactionStore configures the sealed mapping archive before serving.
// Archived placeholders use a process namespace to keep old records intact
// when a new gateway starts numbering again.
func (s *Server) UseRedactionStore(dir string, key []byte) error {
	if dir == "" {
		s.redactions = nil
		s.redact = redact.New(redact.Config{Policies: s.Config().Redaction.Policies})
		return nil
	}
	if len(key) == 0 {
		return redactstore.ErrNoKey
	}
	s.redactions = redactstore.Open(dir, key)
	s.redact = redact.New(redact.Config{Policies: s.Config().Redaction.Policies, Format: func(kind redact.Kind, n int) string {
		return fmt.Sprintf("[[%s_%s_%d]]", strings.ToUpper(string(kind)), s.instance, n)
	}})
	return nil
}

// nextSequence returns a per-process increasing number for request identity.
func (s *Server) newRequestID() string {
	return ledger.NewID(s.instance, fmt.Sprint(s.sequence.Add(1)))
}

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
		policies:  map[string]gateway.TokenPolicy{},
		upstreams: map[string]config.Upstream{},
		resolve:   resolve,
		// Redirects are disabled: an outbound request carries a credential,
		// and a 30x would replay it to a host the config did not name.
		//
		// The transport is NOT http.DefaultTransport. That one leaves
		// TLSClientConfig nil, and a nil config means Go's floor is whatever the
		// runtime still accepts — today it still completes a TLS 1.0 handshake.
		// An upstream credential crossing that channel is the thing SEC-01's
		// "TLS/认证" clause is about, and the SMTP sender in go-core/remote/send.go
		// already pins MinVersion: tls.VersionTLS12 for the same reason. Saying it
		// once per outbound channel beats inheriting a runtime default that can
		// move under us.
		client: &http.Client{
			Timeout:       0,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport:     upstreamTransport(),
		},
		redact:   redact.New(redact.Config{Policies: cfg.Redaction.Policies}),
		instance: instanceID(),
		now:      time.Now,
	}
	for _, t := range cfg.Tokens {
		s.tokens[t.Hash] = t.ID
		policy, err := t.Policy(0)
		if err != nil {
			return nil, fmt.Errorf("server: token %s: %w", t.ID, err)
		}
		s.policies[t.ID] = policy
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
	s.selection = selection.clock(s.now)
	// The resolver is built here, not per request: a refusal is a load-time
	// error, and an unset resolver would panic on the first request.
	router, err := cfg.Resolver()
	if err != nil {
		return nil, err
	}
	s.router = router
	stages, err := buildGovernance(cfg)
	if err != nil {
		return nil, err
	}
	s.stages = stages
	s.cache = buildCache(cfg)
	s.reservations = gateway.NewReservationLedger()
	s.groupBudgets = groupBudgetTable(cfg)
	s.routeBudgets = routeBudgetTable(cfg)
	s.groupReservations = gateway.NewReservationLedger()
	s.routeReservations = gateway.NewReservationLedger()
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
	// Every declared endpoint family gets a handler, including the ones this
	// build does not serve: a known path that is not implemented answers with
	// its reason, while a path this gateway never heard of stays a 404.
	for _, ep := range gateway.AllEndpoints() {
		mux.HandleFunc(ep.HTTPPath, s.handleEndpoint(ep))
	}
	return mux
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/healthz" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok", "config_version": s.Config().SchemaVersion, "ledger_ok": s.ledger != nil,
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
	key := "sha256:" + hex.EncodeToString(sum[:])
	s.mu.Lock()
	id, ok := s.tokens[key]
	s.mu.Unlock()
	return id, ok
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.auth(r); !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	models := []map[string]string{}
	for _, route := range s.Config().Routes {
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
	// Routing resolves the requested name — through a condition rule, then an
	// alias — into the model a route declares. Facts come from the bytes; the
	// ones this surface cannot see (project, touched path) stay unknown, so a
	// rule that needs them never matches.
	requested := probe.Model
	routeFacts, factErr := convert.RequestFacts(from, body)
	if factErr != nil {
		// Facts are routing input, not request validation: a body the converter
		// cannot read is refused later with the converter's own answer. Only a
		// protocol that has no fact reader is a local error.
		routeFacts = gateway.Facts{}
	}
	if minutes, ok := localMinutes(s.now()); ok {
		routeFacts.LocalMinutes = &minutes
	}
	// Governance runs before routing: a stage that denies a model must not
	// spend a route lookup, a member selection or an upstream request.
	decision, ok := s.governRequest(w, requested, len(body))
	if !ok {
		return
	}
	resolved := s.router.Resolve(requested, routeFacts)
	if resolved.Unrouted {
		http.Error(w, "model not allowed", http.StatusForbidden)
		return
	}
	// The token's own four limits come from the journal, so a restart cannot hand
	// a spent budget back; the in-flight claim closes the window where two
	// requests arriving together both saw the same recorded spend and both
	// passed. The order of the refusals is the order an operator fixes them.
	estimate := budgetEstimate(len(body), maxOutputOf(body))
	claim, allowed, reason := s.reserveBudget(token, resolved.Model, r.RemoteAddr, estimate)
	if !allowed {
		status := http.StatusForbidden
		if reason == gateway.TokenBudgetExceeded || reason == gateway.GroupBudgetExceeded || reason == gateway.RouteBudgetExceeded {
			// A spent budget is a limit, not a permission problem: 429 with a
			// hint is the honest answer for a caller deciding whether to retry.
			status = http.StatusTooManyRequests
			w.Header().Set("Retry-After", "60")
		} else if reason == budgetLedgerUnavailable {
			status = http.StatusServiceUnavailable
		}
		http.Error(w, reason, status)
		return
	}
	// The claim is released on every exit below, settled or not: a hold that
	// outlives its request shrinks the budget for everything after it.
	if !claim.Empty() {
		defer s.settleBudget(token, claim)
	}
	model := resolved.Model
	route := s.findRoute(model, token)
	if route == nil {
		http.Error(w, "model not allowed", http.StatusForbidden)
		return
	}
	// An alias changes the name the upstream sees; the field has to travel.
	// Skipping this would send the client's alias to an upstream that never
	// declared it. When nothing changed the original bytes stay untouched.
	if model != requested {
		body, factErr = convert.RewriteModel(from, body, model)
		if factErr != nil {
			http.Error(w, "request body is not a JSON object", http.StatusBadRequest)
			return
		}
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// The route is walked while nothing has been written to the client. The
	// first attempt that produces a reply owns this request; a member that
	// fails with a retryable class before any byte is emitted is cooled and the
	// next member is tried. Every attempt is its own ledger record.
	// Every member this request already tried is excluded, so a route with two
	// failing candidates stops instead of alternating between them.
	tried := make(map[string]bool, len(route.Members))
	lastClass, lastStatus := "no_candidate", http.StatusServiceUnavailable
	requestID := s.newRequestID()
	attempts := 0
	// A single-candidate route has nowhere to fail over to, so GW-06's "retry
	// before the first byte" can only be honoured by retrying that member. The
	// budget from gateway.Budget() decides how many times; -1 means "select
	// normally" for every other route.
	retryIndex := -1
	retriesUsed := uint32(0)
	for {
		index, member, err := s.selection.pickOrRetry(route.Model, tried, retryIndex)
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
		to := config.ProtocolOf(up)
		// A member may spell the same model differently. The ledger keeps
		// recording the route's model — that is what the price table prices — while
		// the upstream receives its own name.
		upstreamModel := model
		if member.Model != "" {
			upstreamModel = member.Model
		}
		payload := body
		if upstreamModel != model {
			payload, err = convert.RewriteModel(from, payload, upstreamModel)
			if err != nil {
				s.selection.release(route.Model, index)
				http.Error(w, "request body is not a JSON object", http.StatusBadRequest)
				return
			}
		}
		if from != to {
			payload, err = convert.Convert(from, to, facts, body)
			if err != nil {
				// Nothing left this process: the selection never became a
				// request, so this is not the upstream's failure and no other
				// candidate can fix a request that cannot be converted.
				s.selection.release(route.Model, index)
				http.Error(w, "request is not convertible to upstream protocol", http.StatusBadRequest)
				return
			}
		}
		// Field rewrites run on the converted payload: they edit the body an
		// upstream will parse, which after a protocol conversion is no longer
		// the client's bytes. Doing it earlier would have the converter
		// re-encode a field the operator injected.
		payload, ok = s.applyRewrites(w, &decision, model, payload)
		if !ok {
			s.selection.release(route.Model, index)
			return
		}
		// Redaction and the cache lookup both happen before any intent is
		// written. A hit then produces exactly one record instead of an intent
		// that never gets a result: the journal must not contain an entry for
		// a request that was never sent.
		out := payload
		var restorer *restorer
		if s.Config().Redaction.Enabled && r.Header.Get("X-AgentIsland-No-Redact") != "1" {
			s.redactMu.Lock()
			redacted, result, err := RedactJSON(payload, s.redact)
			s.redactMu.Unlock()
			if err != nil {
				s.selection.release(route.Model, index)
				http.Error(w, "invalid JSON body", http.StatusBadRequest)
				return
			}
			out = redacted
			placeholders := placeholdersOf(result.Spans)
			if _, err := s.redactions.Add(placeholders); err != nil {
				s.selection.release(route.Model, index)
				http.Error(w, "redaction mapping unavailable", http.StatusServiceUnavailable)
				return
			}
			restorer = restoreForRequest(placeholders)
		}
		// The cache key is over the bytes that will actually go upstream: that
		// is what determines the answer, and hashing the client's original
		// bytes would miss a hit whenever redaction rewrote a value. A stream is
		// never served from cache: its whole value is the arrival order of
		// frames, and a stored copy would not be that.
		var key gateway.CacheKey
		if s.cache != nil && !probe.Stream && r.Header.Get("X-AgentIsland-No-Cache") != "1" {
			// The key carries the upstream's own name: two members that spell the
			// same route differently must not share an answer, because the
			// upstreams behind them are different services.
			key = gateway.NewCacheKey(up.Name, upstreamModel, string(to), out)
			if s.lookupCache(w, key, token, model, requestID, claim, restorer) {
				s.selection.release(route.Model, index)
				return
			}
		}
		id := ledger.NewID(requestID, fmt.Sprint(attempts))
		started := time.Now()
		if err := s.ledger.WriteIntent(ledger.Intent{ID: id, RequestID: requestID, Attempt: attempts, AtMS: started.UnixMilli(), Token: token, Model: model, Requested: requested, Routing: resolved.Source, Upstream: up.Name, Account: up.Account, Strategy: string(route.Strategy), Tags: decision.Tags, Project: claim.project, GroupID: claim.groupID}); err != nil {
			s.selection.release(route.Model, index)
			http.Error(w, "ledger unavailable", http.StatusServiceUnavailable)
			return
		}
		resp, failure := s.attempt(ctx, up, to, convert.StreamMeta{Model: model, ID: id}, out, probe.Stream,
			func() { s.selection.dispatched(route.Model, index) },
			func() { s.selection.release(route.Model, index) })
		if failure != nil {
			status := ledger.StatusFailed
			recorded := s.ledger.WriteResult(ledger.Result{ID: id, Status: status, DurationMS: time.Since(started).Milliseconds(), ErrorClass: failure.code}) == nil
			// observe first: it is the single place that counts a consecutive
			// failure, and the cooldown reads that count.
			s.selection.observe(route.Model, index, status, failure.code, r.Context().Err() != nil, recorded, nil)
			failure.cool(s, route.Model, index)
			// Only a retryable class may try another member, and only while the
			// client has seen nothing: a 400 travels to the client unchanged.
			if !failure.retryable || r.Context().Err() != nil {
				http.Error(w, "upstream error", failure.status)
				return
			}
			lastClass, lastStatus = failure.code, failure.status
			// With one member there is no next candidate, so retry this one while
			// the budget allows. Eligibility comes from gateway.Classify through
			// the failure's own classification: throttling is excluded because the
			// peer states when to come back, and credential/request failures cannot
			// be bought by resending.
			// failure.retryable is the eligibility the attempt itself computed
			// (gateway.Classify behind the scenes); the budget is the second
			// question — whether another attempt is still allowed. Asking both
			// here keeps one classifier rather than a second opinion.
			if len(route.Members) == 1 && failure.retryable && retriesUsed < gateway.MaxRetriesPerCandidate {
				// Retrying the same candidate immediately doubles a transient blip
				// into two back-to-back requests. When the peer said how long to wait,
				// wait that long — the number comes from the peer, not from a value
				// invented here. A peer that said nothing gets no invented delay; the
				// wait must stay interruptible by the client either way.
				if failure.retryAfter > 0 {
					s.waitBeforeRetry(r.Context(), failure.retryAfter)
				}
				if r.Context().Err() != nil {
					http.Error(w, "upstream error", failure.status)
					return
				}
				retriesUsed++
				retryIndex = index
				continue
			}
			// Otherwise this member is not retried: the route walks to the next
			// candidate. Two candidates are two independent services, so trying the
			// other one is more likely to help than repeating this one — and the
			// existing contract ("each candidate is tried once") is what the
			// selection tests pin.
			retryIndex = -1
			tried[member.Name] = true
			continue
		}
		deferred := resp.Body
		defer deferred.Close()
		var status ledger.Status
		var errClass string
		var usage map[string]int64
		// cacheable is the exact bytes the client received, and only set when
		// the answer is complete. A stream never sets it.
		var cacheable []byte
		if probe.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			if from == to {
				status, errClass, usage = s.copySSE(w, resp.Body, to, restorer)
			} else {
				status, errClass, usage = s.copyConvertedSSE(w, resp.Body, from, to, convert.StreamMeta{Model: model, ID: id}, restorer)
			}
		} else {
			status, errClass, usage, cacheable = s.writeJSON(w, resp.Body, from, to, restorer)
		}
		if cacheable != nil && status == ledger.StatusOK && len(key.BodyDigest) != 0 {
			s.storeCache(key, cacheable, true, usage)
		}
		result := ledger.Result{ID: id, Status: status, DurationMS: time.Since(started).Milliseconds(), Usage: usage, ErrorClass: errClass}
		recorded := s.ledger.WriteResult(result) == nil
		if !recorded && !probe.Stream {
			http.Error(w, "ledger write failed", http.StatusInternalServerError)
		}
		s.selection.observe(route.Model, index, status, errClass, r.Context().Err() != nil, recorded, usage)
		if status != ledger.StatusOK && errClass != "" && r.Context().Err() == nil && retryableClass(errClass) {
			// The reply may already have reached the client; the member still
			// earns the cooldown, because the failure was the upstream's.
			if s.selection.failed(route.Model, index, failureThreshold) || errClass == "http_429" {
				s.selection.cooldown(route.Model, index, s.window())
			}
		} else if status == ledger.StatusOK {
			s.selection.recovered(route.Model, index)
		}
		return
	}
}

func (s *Server) findRoute(model, token string) *config.Route {
	s.mu.Lock()
	defer s.mu.Unlock()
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

// attempt sends one request to one upstream and returns the reply without
// writing anything to the client. Only after this succeeds does the caller emit
// it, which is what makes "no bytes written yet" a real precondition for trying
// another candidate rather than a hopeful assumption.
//
// Every early exit here is a local refusal or an upstream failure that no
// client has seen: the caller may try the next member, and onAbort drops the
// pace reservation this attempt was holding.
func (s *Server) attempt(ctx context.Context, up config.Upstream, to gateway.Protocol, meta convert.StreamMeta, body []byte, stream bool, onSend, onAbort func()) (*http.Response, *attemptError) {
	// Every exit before onSend is a local refusal: the request never left the
	// process, so onAbort drops the pace reservation it was holding.
	endpoint, ok := upstreamPath(to, up.BaseURL, meta.Model, stream)
	if !ok {
		onAbort()
		return nil, &attemptError{code: "protocol_unsupported", status: http.StatusBadGateway}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		onAbort()
		return nil, &attemptError{code: "request_build", status: http.StatusBadGateway, retryable: true}
	}
	key, err := s.resolve(up.AuthRef)
	if err != nil {
		// The message names the reference, never the secret.
		onAbort()
		return nil, &attemptError{code: "credential_missing", status: http.StatusBadGateway, retryable: true}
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
		return nil, &attemptError{code: "upstream_connection", status: http.StatusBadGateway, retryable: ctx.Err() == nil, dial: true}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &attemptError{
			code: fmt.Sprintf("http_%d", resp.StatusCode), status: resp.StatusCode,
			retryable: retryableStatus(resp.StatusCode), dial: true, retryAfter: retryAfter(resp),
		}
	}
	ct := resp.Header.Get("Content-Type")
	if stream {
		mediaType, _, _ := mime.ParseMediaType(ct)
		if mediaType != "text/event-stream" {
			resp.Body.Close()
			return nil, &attemptError{code: "unexpected_stream_content_type", status: http.StatusBadGateway, retryable: true}
		}
	} else if strings.Contains(ct, "text/event-stream") {
		resp.Body.Close()
		return nil, &attemptError{code: "unexpected_stream", status: http.StatusBadGateway}
	}
	return resp, nil
}

// writeJSON reads the bounded upstream reply, converts it when the protocols
// differ, and only then writes headers. A malformed or unconvertible upstream
// body is a 502, not a partial success.
// The fourth return is the answer the client received, present only when the
// reply was complete and is therefore safe to reuse. A conversion failure
// returns nil there: half an answer must never be stored as the whole one.
func (s *Server) writeJSON(w http.ResponseWriter, body io.Reader, from, to gateway.Protocol, restore *restorer) (ledger.Status, string, map[string]int64, []byte) {
	// The fourth return is the answer as it stands after conversion, which is
	// what goes in the cache: a hit is replayed to a different client, and that
	// client never sent the values this request had restored. Storing the
	// restored bytes would hand it the originals.
	status, class, usage, stored, sent := s.writeJSONAnswer(w, body, from, to, restore)
	_ = sent
	return status, class, usage, stored
}

func (s *Server) writeJSONAnswer(w http.ResponseWriter, body io.Reader, from, to gateway.Protocol, restore *restorer) (ledger.Status, string, map[string]int64, []byte, []byte) {
	raw, err := io.ReadAll(io.LimitReader(body, MaxBody+1))
	if err != nil || len(raw) > MaxBody {
		http.Error(w, "upstream reply too large or unreadable", http.StatusBadGateway)
		return ledger.StatusFailed, "upstream_body", nil, nil, nil
	}
	out := raw
	if from != to {
		out, err = convert.ConvertResponse(to, from, raw)
		if err != nil {
			http.Error(w, "upstream reply is not convertible", http.StatusBadGateway)
			return ledger.StatusFailed, "response_convert", nil, nil, nil
		}
	}
	// A response-side ceiling is enforced before anything is written. Cutting
	// the finished answer at a byte offset would hand the client bytes that are
	// no longer JSON, which is the same defect the request side refuses to
	// commit: an upper bound means the answer does not fit, not that half of it
	// is served.
	if decision := s.govern(gateway.StageResponse, "", len(out)); decision.TruncatedTo > 0 {
		http.Error(w, "upstream reply exceeds the governance ceiling of stage "+decision.Stage, http.StatusBadGateway)
		return ledger.StatusFailed, "governance_response_limit", nil, nil, nil
	}
	// The client always receives the upstream's own bytes here; the accounting
	// is read from those same bytes separately. Without this a non-streaming
	// request would record no usage at all, and a token budget could never be
	// spent — which is the state this slice had to fix.
	usage := usageMap(convert.ResponseUsage(to, raw))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	// The client sees the restored bytes and the cache keeps them: a later hit
	// would otherwise replay placeholders into a client that never sent the
	// secret. The accounting still reads the upstream's own bytes, because
	// usage is what the upstream billed, not what was displayed.
	var sent []byte
	if restore.Active() {
		sent = restoreJSON(out, restore)
	} else {
		sent = out
	}
	if _, err := w.Write(sent); err != nil {
		return ledger.StatusInterrupted, "body_write", nil, nil, nil
	}
	return ledger.StatusOK, "", usage, out, sent
}

// Serve starts the loopback listener. A second instance on the same state
// directory is rejected by the caller-supplied single-instance lock.
func (s *Server) Serve() error {
	listen := s.Config().Listen
	addr := fmt.Sprintf("%s:%d", listen.Host, listen.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	// The listener and the http.Server are read by Shutdown from another
	// goroutine (a signal handler or a test cleanup), so they are published under
	// the same mutex Shutdown takes. Writing them unguarded is a real race: Serve
	// can be at this line while Shutdown is already reading s.srv.
	s.mu.Lock()
	s.srv = &http.Server{Handler: s.Handler(), ReadHeaderTimeout: ConnTimeout, IdleTimeout: IdleTimeout}
	server := s.srv
	s.mu.Unlock()
	// The listener is used only through this local variable. The struct used to
	// keep a copy in s.ln that nothing ever read: a dead field that only served as
	// another unsynchronised write for Shutdown to race against.
	return server.Serve(ln)
}

// Shutdown stops accepting, drains in-flight requests for up to 30s.
func (s *Server) Shutdown() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	// Read the server under the same lock Serve publishes it under, then use the
	// local copy: the race was on the field itself, so taking a copy once inside
	// the critical section is what removes it.
	server := s.srv
	s.mu.Unlock()
	if server == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return server.Shutdown(ctx)
}

// waitBeforeRetry performs the peer-stated wait, interruptibly. A cancelled
// client stops it: waiting for a caller that has already gone is wasted time,
// and the retry it was waiting for would be thrown away.
func (s *Server) waitBeforeRetry(ctx context.Context, d time.Duration) {
	if s.retryWait != nil {
		s.retryWait(d)
		return
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

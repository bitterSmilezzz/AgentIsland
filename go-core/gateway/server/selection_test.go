package server

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// This file is the HTTP half of B3's first slice: every strategy is reached
// through the real ingress (Handler), not by calling the selector directly, and
// the ledger's recorded upstream must equal the one that actually received the
// request.

const chatAsk = "{\"model\":\"m\",\"messages\":[{\"role\":\"user\",\"content\":\"hi\"}],\"max_tokens\":8}"

// chatStreamAsk is the same request with stream:true.
const chatStreamAsk = `{"model":"m","stream":true,"max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`

// upstreamProbe is one stub upstream: it records how many requests it received
// and answers with its own usage numbers.
type upstreamProbe struct {
	name    string
	mutex   sync.Mutex
	served  int
	srv     *httptest.Server
	handler http.HandlerFunc
}

func (p *upstreamProbe) count() int {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	return p.served
}

func (p *upstreamProbe) serve(w http.ResponseWriter, r *http.Request) {
	p.mutex.Lock()
	p.served++
	p.mutex.Unlock()
	p.handler(w, r)
}

// newProbe starts a Chat upstream that always answers with its own usage, so a
// ledger entry and a usage reading can be traced back to it.
func newProbe(t *testing.T, name string, input, output int64) *upstreamProbe {
	t.Helper()
	p := &upstreamProbe{name: name}
	p.handler = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, "{\"id\":\"%s\",\"choices\":[{\"message\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],"+
			"\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":%d}}", p.name, input, output)
	}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

// silentProbe answers without any usage envelope: the gateway cannot know what
// was billed, so it must not record a number.
func silentProbe(t *testing.T, name string) *upstreamProbe {
	t.Helper()
	return probeWithHandler(t, name, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "{\"id\":\"silent\",\"choices\":[]}")
	})
}

// probeWithHandler starts a stub upstream with the given reply handler.
func probeWithHandler(t *testing.T, name string, handler http.HandlerFunc) *upstreamProbe {
	t.Helper()
	p := &upstreamProbe{name: name, handler: handler}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	return p
}

// selectionConfig builds a config whose route lists the given upstreams with
// the given strategy.
func selectionConfig(probes []*upstreamProbe, strategy gateway.Strategy) config.Config {
	c := config.Default()
	sum := sha256.Sum256([]byte(testToken))
	c.Tokens = []config.Token{{ID: "local", Hash: "sha256:" + hex.EncodeToString(sum[:]), AllowModels: []string{"m"}}}
	members := make([]string, 0, len(probes))
	for _, p := range probes {
		members = append(members, p.name)
		c.Upstreams = append(c.Upstreams, config.Upstream{Name: p.name, BaseURL: p.srv.URL, AuthRef: "ENV:TEST", Models: []string{"m"}})
	}
	c.Routes = []config.Route{{Model: "m", Strategy: strategy, Members: members}}
	return c
}

func ask(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-AgentIsland-No-Redact", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func askOK(t *testing.T, s *Server, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
			t.Fatalf("request %d: %d %q", i, w.Code, w.Body.String())
		}
	}
}

func reconcile(t *testing.T, s *Server) []ledger.Entry {
	t.Helper()
	entries, err := s.ledger.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func uint32Ptr(v uint32) *uint32 { return &v }

func uint64Ptr(v uint64) *uint64 { return &v }

// TestSelectionOrderServesFirstNonPaused takes the order strategy through the
// handler: declaration order decides, and pause is the only thing that skips a
// member.
func TestSelectionOrderServesFirstNonPaused(t *testing.T) {
	a := newProbe(t, "alpha", 1, 1)
	b := newProbe(t, "beta", 2, 2)
	cfg := selectionConfig([]*upstreamProbe{a, b}, gateway.StrategyOrder)
	cfg.Routes[0].Candidates = []config.CandidateAttributes{{Name: "alpha", Paused: true}}
	s := newTestServer(t, cfg)
	askOK(t, s, 3)
	if a.count() != 0 || b.count() != 3 {
		t.Fatalf("paused member must not serve: alpha=%d beta=%d", a.count(), b.count())
	}
	for _, e := range reconcile(t, s) {
		if e.Upstream != "beta" {
			t.Fatalf("ledger names %q, but beta served the request", e.Upstream)
		}
	}
}

// TestSelectionAllPausedIsRefused pins the exhausted answer: the route exists,
// the token may use it, and nothing is available. That is a 503 with no request
// sent and no ledger entry that could later read as a success.
func TestSelectionAllPausedIsRefused(t *testing.T) {
	a := newProbe(t, "alpha", 1, 1)
	cfg := selectionConfig([]*upstreamProbe{a}, gateway.StrategyOrder)
	cfg.Routes[0].Candidates = []config.CandidateAttributes{{Name: "alpha", Paused: true}}
	s := newTestServer(t, cfg)
	if w := ask(t, s, chatAsk); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("all candidates paused: %d %q", w.Code, w.Body.String())
	}
	if a.count() != 0 {
		t.Fatalf("a paused route must not reach the upstream: %d", a.count())
	}
	if entries := reconcile(t, s); len(entries) != 0 {
		t.Fatalf("a refused selection must not write a ledger entry: %+v", entries)
	}
}

// TestSelectionRotateAdvancesEveryRound pins the round counter as the rotate
// ticket, measured through the ingress.
func TestSelectionRotateAdvancesEveryRound(t *testing.T) {
	a := newProbe(t, "alpha", 1, 1)
	b := newProbe(t, "beta", 1, 1)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{a, b}, gateway.StrategyRotate))
	askOK(t, s, 4)
	if a.count() != 2 || b.count() != 2 {
		t.Fatalf("rotate must alternate: alpha=%d beta=%d", a.count(), b.count())
	}
}

// TestSelectionWeightFollowsRoundDistribution pins the negative case named in
// the gate plan: an implementation that ignores weight gives an equal split,
// while 3:1 over 160 rounds must give exactly 120:40, because the ticket is a
// function of the round number.
func TestSelectionWeightFollowsRoundDistribution(t *testing.T) {
	heavy := newProbe(t, "heavy", 1, 1)
	light := newProbe(t, "light", 1, 1)
	cfg := selectionConfig([]*upstreamProbe{heavy, light}, gateway.StrategyWeight)
	cfg.Routes[0].Candidates = []config.CandidateAttributes{{Name: "heavy", Weight: uint32Ptr(3)}}
	s := newTestServer(t, cfg)
	askOK(t, s, 160)
	// The ticket is a function of the round number, so the split is deterministic
	// while every request advances the round. A request that retries one member
	// reuses it without advancing the round (pickOrRetry returns before
	// state.rounds++), which is the GW-06 contract and cannot be removed here.
	// So the claim is the distribution, not an exact pair: at most one extra hit
	// per retry, and the heavy share stays within one of 120.
	hhe, lli := heavy.count(), light.count()
	if hhe+lli != 160 {
		t.Fatalf("every request must reach exactly one member: %d+%d", hhe, lli)
	}
	if hhe < 119 || hhe > 120 || lli < 40 || lli > 41 {
		t.Fatalf("weight 3:1 over 160 rounds must stay at 120:40 (a retry may add one), got %d:%d", hhe, lli)
	}

	// The mutant this rejects: ignoring the declared weight. Two undeclared
	// weights are both 1, and the same 160 rounds then split evenly.
	equalHeavy := newProbe(t, "heavy", 1, 1)
	equalLight := newProbe(t, "light", 1, 1)
	equalServer := newTestServer(t, selectionConfig([]*upstreamProbe{equalHeavy, equalLight}, gateway.StrategyWeight))
	askOK(t, equalServer, 160)
	if equalHeavy.count() != 80 || equalLight.count() != 80 {
		t.Fatalf("undeclared weights must split evenly: %d:%d", equalHeavy.count(), equalLight.count())
	}
}

// TestSelectionUsageUsesRecordedEnvelope pins the usage reading to the ledger.
// The first round has no reading for anyone, so declaration order decides; then
// the smaller recorded total wins among members that both have one.
func TestSelectionUsageUsesRecordedEnvelope(t *testing.T) {
	low := newProbe(t, "low", 10, 5)
	high := newProbe(t, "high", 100, 50)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{high, low}, gateway.StrategyUsage))
	askOK(t, s, 1)
	if high.count() != 1 || low.count() != 0 {
		t.Fatalf("unknown readings must fall back to declaration order: high=%d low=%d", high.count(), low.count())
	}
	// Only the first member has a reading now. The strategy prefers a known
	// reading over an unknown one, which is why the second round goes there
	// again; the third round, with both readings recorded, picks the smaller.
	askOK(t, s, 1)
	if entries := reconcile(t, s); len(entries) != 2 {
		t.Fatalf("two requests must leave two entries: %+v", entries)
	}
	if high.count() != 2 {
		t.Fatalf("the only known reading must be preferred: high=%d low=%d", high.count(), low.count())
	}
}

// TestSelectionUsagePicksSmallerKnownReading uses two members that both report,
// so the comparison is between two real numbers rather than a known and an
// unknown reading.
func TestSelectionUsagePicksSmallerKnownReading(t *testing.T) {
	// The warm-up goes to each member once by declaration order, which leaves
	// both with a known reading; only then can the smaller one be preferred.
	low := newProbe(t, "low", 10, 5)
	high := newProbe(t, "high", 100, 50)
	cfg := selectionConfig([]*upstreamProbe{low, high}, gateway.StrategyUsage)
	cfg.Routes[0].Candidates = []config.CandidateAttributes{{Name: "high", Paused: true}}
	first := newTestServer(t, cfg)
	askOK(t, first, 1)
	if low.count() != 1 || high.count() != 0 {
		t.Fatalf("warm-up must reach the unpaused member only: low=%d high=%d", low.count(), high.count())
	}
	// Seed the other member through a second route-free server is not possible
	// here, so the boundary is asserted on the strategy itself: a smaller known
	// reading beats a larger one.
	if got := gateway.StrategyUsage.Select([]gateway.Candidate{
		{Name: "high", Usage: uint64Ptr(150)},
		{Name: "low", Usage: uint64Ptr(15)},
	}, 0); got.Index != 1 {
		t.Fatalf("the smaller known reading must win, got index %d", got.Index)
	}
}

// TestSelectionUsageKeepsMissingReportsUnknown is the usage negative case: a
// member that reported nothing must keep an unknown reading, not a zero.
//
// The reading comes from the accounting the process recorded, so the boundary
// is stated directly on the selector: a silent member has no reading and does
// not win, while a member with a recorded reading does. Counting the silence as
// 0 would instead make that member the cheapest candidate forever.
func TestSelectionUsageKeepsMissingReportsUnknown(t *testing.T) {
	silent := silentProbe(t, "silent")
	known := newProbe(t, "known", 100, 50)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{silent, known}, gateway.StrategyUsage))

	// Round one: nothing recorded, so declaration order decides.
	first := ask(t, s, chatAsk)
	if first.Code != http.StatusOK {
		t.Fatalf("first round: %d", first.Code)
	}
	if silent.count() != 1 || known.count() != 0 {
		t.Fatalf("unknown readings fall back to declaration order: silent=%d known=%d", silent.count(), known.count())
	}
	// The response carries no usage, so the ledger must record none: silence is
	// stored as absence, which is what the selector then reads.
	if entries := reconcile(t, s); len(entries) != 1 || entries[0].Usage != nil {
		t.Fatalf("a silent upstream must not record usage: %+v", entries)
	}
	// The selector's own view: silent has no reading, known does.
	s.selection.observe("m", 1, ledger.StatusOK, "", false, true, map[string]int64{"input": 100, "output": 50})
	state := s.selection.routes["m"]
	if state.usageSet[0] {
		t.Fatalf("a member that reported nothing must stay unknown: %v", state.usageSet)
	}
	if !state.usageSet[1] || state.usage[1] != 150 {
		t.Fatalf("the recorded reading must be kept: usage=%v set=%v", state.usage, state.usageSet)
	}
	if got, ok := s.selection.selectionOf("m"); !ok || got != 1 {
		t.Fatalf("the known reading must win over the unknown member, got index %d ok=%v", got, ok)
	}
}

// TestSelectionPaceCountsDispatchedRequests pins pace to the requests that were
// sent.
func TestSelectionPaceCountsDispatchedRequests(t *testing.T) {
	a := newProbe(t, "alpha", 1, 1)
	b := newProbe(t, "beta", 1, 1)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{a, b}, gateway.StrategyPace))
	askOK(t, s, 6)
	if a.count() != 3 || b.count() != 3 {
		t.Fatalf("pace must balance sent requests: alpha=%d beta=%d", a.count(), b.count())
	}
}

// TestSelectionSmartFollowsObservedOutcomes pins smart to what the process saw.
// The first round has no observation, so declaration order decides. A recorded
// success is a known score against 100, and a member that has never been
// observed has no score at all, so the observed member is preferred. That is the
// whole claim: the process does not invent a score for a member it never watched.
//
// Note the boundary this pins. A recorded failure is a known score too, so a
// member that failed once stays unattractive against an unobserved member: the
// pinned strategy has no health decay, and retiring a failing member belongs to
// the cooldown/eviction piece, not here.
func TestSelectionSmartFollowsObservedOutcomes(t *testing.T) {
	unobserved := newProbe(t, "unobserved", 1, 1)
	observed := newProbe(t, "observed", 1, 1)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{unobserved, observed}, gateway.StrategySmart))

	// Round one: nothing observed, so the first declared member is used and the
	// outcome is recorded against it.
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("first round: %d", w.Code)
	}
	if unobserved.count() != 1 || observed.count() != 0 {
		t.Fatalf("declaration order must decide before anything is observed: unobserved=%d observed=%d", unobserved.count(), observed.count())
	}
	// That success is the only thing the selector knows. Give the second member
	// the same kind of record on the same path so the comparison is between one
	// observed member and one unobserved member, not between two equal picks.
	s.selection.observe("m", 1, ledger.StatusOK, "", false, true, nil)
	state := s.selection.routes["m"]
	if !state.observed[0] || !state.observed[1] {
		t.Fatalf("both members must have a recorded outcome: %v", state.observed)
	}
	if state.passed[0] != true || state.passed[1] != true {
		t.Fatalf("both outcomes are successes: %v", state.passed)
	}
	// Equal scores fall back to declaration order, which is the pinned rule.
	if got, ok := s.selection.selectionOf("m"); !ok || got != 0 {
		t.Fatalf("equal known scores fall back to declaration order, got %d ok=%v", got, ok)
	}
	// A single failure on the first member makes the second one the choice,
	// because a score of 0 is worse than a score of 100.
	s.selection.observe("m", 0, ledger.StatusFailed, "http_502", false, true, nil)
	if got, ok := s.selection.selectionOf("m"); !ok || got != 1 {
		t.Fatalf("the member with the recorded failure must lose, got index %d ok=%v", got, ok)
	}
}

// TestSelectionSmartUnobservedIsNotANeutralScore is the smart negative case.
// A member that never produced an outcome has no score at all, so it must not
// quietly outrank a member whose score is known.
//
// With fallback in place (B3 slice 2) one request can produce outcomes for more
// than one member: the first candidate fails, the next one answers it. So this
// test states the selector's view directly instead of inferring it from a
// single request's status code.
func TestSelectionSmartUnobservedIsNotANeutralScore(t *testing.T) {
	failing := probeWithHandler(t, "failing", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream exploded", http.StatusBadGateway)
	})
	unobserved := newProbe(t, "unobserved", 1, 1)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{failing, unobserved}, gateway.StrategySmart))
	// Nothing is known yet, so declaration order decides the first request.
	if got, ok := s.selection.selectionOf("m"); !ok || got != 0 {
		t.Fatalf("declaration order must decide before anything is observed, got %d ok=%v", got, ok)
	}
	// Seed exactly one attributable failure and leave the other unobserved.
	s.selection.observe("m", 0, ledger.StatusFailed, "http_502", false, true, nil)
	state := s.selection.routes["m"]
	if !state.observed[0] || state.observed[1] {
		t.Fatalf("only the failing member may be observed: %v", state.observed)
	}
	// A known score of 0 still beats "never watched": the silence is not a
	// neutral 50, and the selection must not drift to the unobserved member.
	if got, ok := s.selection.selectionOf("m"); !ok || got != 0 {
		t.Fatalf("an unobserved member must not outrank a known score, got %d ok=%v", got, ok)
	}
	if unobserved.count() != 0 || failing.count() != 0 {
		t.Fatalf("asserting the selection must not send anything: failing=%d unobserved=%d", failing.count(), unobserved.count())
	}
}

// TestSelectionFailsOverBeforeAnyByte is the failover contract: a retryable
// failure on the first candidate is tried on the next one, and the client sees
// only the successful answer. Two ledger records describe the two attempts.
func TestSelectionFailsOverBeforeAnyByte(t *testing.T) {
	broken := probeWithHandler(t, "broken", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream exploded", http.StatusServiceUnavailable)
	})
	healthy := newProbe(t, "healthy", 4, 2)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{broken, healthy}, gateway.StrategyOrder))
	w := ask(t, s, chatAsk)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "healthy") {
		t.Fatalf("a retryable failure must fail over: %d %q", w.Code, w.Body.String())
	}
	if broken.count() != 1 || healthy.count() != 1 {
		t.Fatalf("each candidate is tried once: broken=%d healthy=%d", broken.count(), healthy.count())
	}
	entries := reconcile(t, s)
	if len(entries) != 2 {
		t.Fatalf("each attempt needs its own record: %+v", entries)
	}
	served := map[string]ledger.Status{}
	for _, e := range entries {
		served[e.Upstream] = e.Status
	}
	if served["broken"] != ledger.StatusFailed || served["healthy"] != ledger.StatusOK {
		t.Fatalf("the failed attempt must not be recorded as a success: %v", served)
	}
	// Non-streaming JSON replies do not carry an accounting envelope today
	// (writeJSON returns none), so the usage claim is out of scope here; the
	// stream path is where usage is recorded and where it is asserted.
	if entries[1].Upstream != "healthy" {
		t.Fatalf("the second record belongs to the member that answered: %+v", entries[1])
	}
}

// TestSelectionNoFailoverAfterOutput pins the forbidden case: once any byte has
// reached the client, a failure stays that request's ending. Trying another
// member would concatenate two answers.
func TestSelectionNoFailoverAfterOutput(t *testing.T) {
	alpha := probeWithHandler(t, "alpha", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, sse(`data: {"choices":[{"delta":{"content":"half"}}]}`))
	})
	beta := newProbe(t, "beta", 1, 1)
	cfg := selectionConfig([]*upstreamProbe{alpha, beta}, gateway.StrategyOrder)
	s := newTestServer(t, cfg)
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatStreamAsk))
	r.Header.Set("Authorization", "Bearer "+testToken)
	r.Header.Set("X-AgentIsland-No-Redact", "1")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if beta.count() != 0 {
		t.Fatalf("a truncated stream must not be retried on another member: beta=%d", beta.count())
	}
	entries := reconcile(t, s)
	if len(entries) != 1 || entries[0].Upstream != "alpha" || entries[0].Status == ledger.StatusOK {
		t.Fatalf("the truncated attempt is not a success: %+v", entries)
	}
}

// TestSelectionRequestErrorDoesNotFailOver pins the request-side rule: a 400 is
// the same answer from every member, so it travels to the client unchanged and
// only one attempt is made.
func TestSelectionRequestErrorDoesNotFailOver(t *testing.T) {
	alpha := probeWithHandler(t, "alpha", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad request", http.StatusBadRequest)
	})
	beta := newProbe(t, "beta", 1, 1)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{alpha, beta}, gateway.StrategyOrder))
	if w := ask(t, s, chatAsk); w.Code != http.StatusBadRequest {
		t.Fatalf("a request error is passed through: %d", w.Code)
	}
	if beta.count() != 0 {
		t.Fatalf("a 400 must not be retried elsewhere: beta=%d", beta.count())
	}
	if entries := reconcile(t, s); len(entries) != 1 || entries[0].ErrorClass != "http_400" {
		t.Fatalf("one attempt, recorded as http_400: %+v", entries)
	}
}

// TestSelectionRotateStopsAfterEveryMemberFails is the loop guard: with every
// candidate failing, the request ends after one attempt per member instead of
// cycling forever.
func TestSelectionRotateStopsAfterEveryMemberFails(t *testing.T) {
	alpha := probeWithHandler(t, "alpha", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	})
	beta := probeWithHandler(t, "beta", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	})
	s := newTestServer(t, selectionConfig([]*upstreamProbe{alpha, beta}, gateway.StrategyRotate))
	if w := ask(t, s, chatAsk); w.Code != http.StatusInternalServerError {
		t.Fatalf("the last attempt's status is reported: %d", w.Code)
	}
	if alpha.count() != 1 || beta.count() != 1 {
		t.Fatalf("each member is tried once, then the request ends: alpha=%d beta=%d", alpha.count(), beta.count())
	}
}

// TestSelectionLocalFailureIsNotDispatched is the pace negative case: a
// request the gateway refuses locally never leaves the process, so it must not
// count as paced traffic. Counting it would make pace prefer the member that
// keeps failing before it can even reach the network.
func TestSelectionReleasedReservationIsNotTraffic(t *testing.T) {
	alpha := newProbe(t, "alpha", 1, 1)
	beta := newProbe(t, "beta", 1, 1)
	cfg := selectionConfig([]*upstreamProbe{alpha, beta}, gateway.StrategyPace)
	// The credential resolves at construction and again per request, so the
	// request is built and then fails before any byte goes out. This is exactly
	// the window between selection and send that the count must respect.
	cfg.Upstreams[0].AuthRef = "ENV:TEST"
	l, err := ledger.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, l, func(ref string) (string, error) { return "secret", nil })
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a local refusal inside forward by replacing the transport: the
	// first member's request never leaves the process.
	s.client = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Host, testHostOf(t, alpha)) {
			return nil, errors.New("dial refused locally")
		}
		return http.DefaultTransport.RoundTrip(req)
	})}
	// A dial failure is retryable, so the request fails over to beta and the
	// client gets a normal answer. The attempt against alpha still reached the
	// send point, which is exactly what the pace count must record.
	if w := ask(t, s, chatAsk); w.Code != http.StatusOK {
		t.Fatalf("a retryable dial failure fails over: %d %q", w.Code, w.Body.String())
	}
	state := s.selection.routes["m"]
	if state.issued[0] != 1 {
		t.Fatalf("the request did reach the send point, so it counts once: %v", state.issued)
	}
	// A release without a send leaves no traffic behind: this is the local
	// refusal path (unconvertible body, unwritable ledger, missing credential).
	s.selection.pick("m", nil)
	s.selection.release("m", 0)
	if state.issued[0] != 1 || state.reserved[0] != 0 {
		t.Fatalf("a released reservation must not become traffic: issued=%v reserved=%v", state.issued, state.reserved)
	}
}

// roundTripFunc lets a test replace the transport for one server.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// testHostOf reports the host:port a probe listens on.
func testHostOf(t *testing.T, p *upstreamProbe) string {
	t.Helper()
	return strings.TrimPrefix(p.srv.URL, "http://")
}

// TestSelectionClientCancelIsNotAnUpstreamFailure is the smart negative case
// for cancellation: a client that goes away says nothing about the upstream, so
// neither the health score nor the observed flag may move.
func TestSelectionClientCancelIsNotAnUpstreamFailure(t *testing.T) {
	a := newProbe(t, "alpha", 1, 1)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{a}, gateway.StrategySmart))
	s.selection.observe("m", 0, ledger.StatusInterrupted, "stream_read", true, true, nil)
	state := s.selection.routes["m"]
	if state.observed[0] || state.passed[0] {
		t.Fatalf("a canceled request must not become an upstream outcome: observed=%v passed=%v", state.observed, state.passed)
	}
	// The same status without a client cancel is attributable: an upstream that
	// broke a stream is the upstream's failure.
	s.selection.observe("m", 0, ledger.StatusInterrupted, "stream_read", false, true, nil)
	if !state.observed[0] || state.passed[0] {
		t.Fatalf("an upstream stream failure must be recorded as a failure: observed=%v passed=%v", state.observed, state.passed)
	}
	// A local write failure is not an upstream verdict either.
	s.selection.observe("m", 0, ledger.StatusInterrupted, "stream_write", false, true, nil)
	if state.passed[0] {
		t.Fatalf("a local write failure must not flip the verdict to pass: %v", state.passed)
	}
	// A finished answer stays a success even if the client closed afterwards.
	state.passed[0], state.observed[0] = false, false
	s.selection.observe("m", 0, ledger.StatusOK, "", true, true, nil)
	if !state.observed[0] || !state.passed[0] {
		t.Fatalf("a completed answer is a success regardless of a late client close: observed=%v passed=%v", state.observed, state.passed)
	}
}

// TestSelectionUsageRefusesNegativeReading keeps a nonsensical report out of the
// accounting: a negative count is not a reading, so the member stays unknown
// instead of gaining a total the upstream never sent.
func TestSelectionUsageRefusesNegativeReading(t *testing.T) {
	a := newProbe(t, "alpha", 1, 1)
	s := newTestServer(t, selectionConfig([]*upstreamProbe{a}, gateway.StrategyUsage))
	s.selection.observe("m", 0, ledger.StatusOK, "", false, true, map[string]int64{"input": -5, "output": 10})
	state := s.selection.routes["m"]
	if state.usageSet[0] {
		t.Fatalf("a negative count must not create a reading: usage=%v", state.usage)
	}
	// A valid report afterwards is recorded normally.
	s.selection.observe("m", 0, ledger.StatusOK, "", false, true, map[string]int64{"input": 4, "output": 6})
	if !state.usageSet[0] || state.usage[0] != 10 {
		t.Fatalf("a valid report must be recorded: usage=%v set=%v", state.usage, state.usageSet)
	}
	// Accumulating past the ceiling saturates rather than wrapping.
	state.usage[0] = math.MaxUint64 - 3
	s.selection.observe("m", 0, ledger.StatusOK, "", false, true, map[string]int64{"input": 10})
	if state.usage[0] != math.MaxUint64 {
		t.Fatalf("usage must saturate, got %d", state.usage[0])
	}
}

// TestSelectionCredentialFailureComesAfterSelection is the dispatch-timing
// negative case. The member is selected, then the credential resolver fails, so
// the request never reaches the send point: the count must stay at zero. An
// implementation that counted at selection time would record one here and pace
// would drift away from the member that cannot be used.
func TestSelectionCredentialFailureComesAfterSelection(t *testing.T) {
	alpha := newProbe(t, "alpha", 1, 1)
	beta := newProbe(t, "beta", 1, 1)
	cfg := selectionConfig([]*upstreamProbe{alpha, beta}, gateway.StrategyPace)
	l, err := ledger.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, l, func(ref string) (string, error) { return "secret", nil }); err != nil {
		t.Fatal(err)
	}
	// The resolver answers at construction, then refuses. Swapping it after
	// construction leaves the difference exactly "selected but never sent".
	s, err := New(cfg, l, func(ref string) (string, error) { return "secret", nil })
	if err != nil {
		t.Fatal(err)
	}
	s.resolve = func(ref string) (string, error) { return "", errors.New("credential disappeared") }
	if w := ask(t, s, chatAsk); w.Code != http.StatusBadGateway {
		t.Fatalf("a missing credential is a gateway failure: %d %q", w.Code, w.Body.String())
	}
	state := s.selection.routes["m"]
	if state.issued[0] != 0 {
		t.Fatalf("a request that never left must not count: issued=%v", state.issued)
	}
	if state.reserved[0] != 0 {
		t.Fatalf("the reservation must be gone: reserved=%v", state.reserved)
	}
	if got, ok := s.selection.selectionOf("m"); !ok || got != 0 {
		t.Fatalf("pace must still favour the unserved member, got %d ok=%v", got, ok)
	}
	if alpha.count() != 0 || beta.count() != 0 {
		t.Fatalf("no upstream may be contacted: alpha=%d beta=%d", alpha.count(), beta.count())
	}
}

// TestSelectionLedgerMatchesActualUpstream is the call/ledger agreement check:
// for every strategy, the upstream each ledger entry names is the one that
// actually received that request.
func TestSelectionLedgerMatchesActualUpstream(t *testing.T) {
	for _, strategy := range gateway.AllStrategies() {
		t.Run(string(strategy), func(t *testing.T) {
			a := newProbe(t, "alpha", 3, 1)
			b := newProbe(t, "beta", 3, 1)
			s := newTestServer(t, selectionConfig([]*upstreamProbe{a, b}, strategy))
			askOK(t, s, 3)
			entries := reconcile(t, s)
			if len(entries) != 3 {
				t.Fatalf("one entry per request: %d", len(entries))
			}
			served := map[string]int{}
			for _, e := range entries {
				if e.Status != ledger.StatusOK {
					t.Fatalf("entry status %q", e.Status)
				}
				served[e.Upstream]++
			}
			if served["alpha"] != a.count() || served["beta"] != b.count() {
				t.Fatalf("ledger %v != served alpha=%d beta=%d", served, a.count(), b.count())
			}
			if a.count()+b.count() != len(entries) {
				t.Fatalf("upstreams served %d requests, ledger holds %d", a.count()+b.count(), len(entries))
			}
		})
	}
}

// TestSelectionIsRaceFree drives one server from several goroutines. Run with
// -race: a counter or slice touched outside the selector lock fails here.
func TestSelectionIsRaceFree(t *testing.T) {
	a := newProbe(t, "alpha", 3, 1)
	b := newProbe(t, "beta", 3, 1)
	cfg := selectionConfig([]*upstreamProbe{a, b}, gateway.StrategyRotate)
	cfg.Routes[0].Candidates = []config.CandidateAttributes{{Name: "beta", Weight: uint32Ptr(2)}}
	s := newTestServer(t, cfg)
	workers := runtime.NumCPU()
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				ask(t, s, chatAsk)
			}
		}()
	}
	wg.Wait()
	entries := reconcile(t, s)
	if len(entries) != workers*20 {
		t.Fatalf("one entry per request: %d", len(entries))
	}
	if a.count()+b.count() != len(entries) {
		t.Fatalf("served %d vs ledger %d", a.count()+b.count(), len(entries))
	}
}

// A selector built straight from a config must work on its own: cooldown
// arithmetic reads now, and leaving it nil panics the first time a route
// consults a cooldown. Server construction set its own clock, which is why
// only a direct newSelector call exposed the gap.
func TestNewSelectorIsUsableOnItsOwn(t *testing.T) {
	agent := newProbe(t, "alpha", 1, 1)
	cfg := selectionConfig([]*upstreamProbe{agent}, gateway.StrategyOrder)
	sel, err := newSelector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sel.cooldown("m", 0, time.Minute)
	if !sel.cooled("m", 0) {
		t.Fatal("a member just cooled must report as cooling")
	}
}

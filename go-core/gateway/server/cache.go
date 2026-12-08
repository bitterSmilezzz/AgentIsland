package server

import (
	"net/http"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/config"
	"agentisland.local/core/gateway/ledger"
)

// cacheUpstream is the shared sentinel. It lives in the gateway package so the
// server and the statistics read the same literal instead of two copies that
// could drift apart.
const cacheUpstream = gateway.CacheUpstreamSentinel

// cacheRevision is the identity of the configuration an entry was stored under.
//
// It is a digest of the whole config, not Describe: Describe counts upstreams
// and routes, so swapping an upstream URL or changing a route strategy kept
// the same label and the cache served answers the new config would not produce.
func (s *Server) cacheRevision() string {
	return config.Revision(s.Config())
}

// lookupCache asks for a stored answer and, on a hit, writes it to the client.
//
// A hit is recorded in the ledger with its own status: an answer served from
// cache cost no upstream call, and a usage page that counted it as a request
// would overstate spend. It is still a served request, so the entry exists.
func (s *Server) lookupCache(w http.ResponseWriter, key gateway.CacheKey, token, model, requestID string, claim budgetHold, restore *restorer) bool {
	if s.cache == nil {
		return false
	}
	found := s.cache.Lookup(key, s.cacheRevision())
	if !found.Hit {
		return false
	}
	// Two identities are needed here. ID names the answer and the revision, so a
	// repeated hit replaces the previous result instead of adding the avoided
	// usage again. RequestID names the request that was served, so a request
	// which failed over and then hit the cache still counts once.
	id := ledger.NewID(token, model, s.instance, "cache", key.String(), s.cacheRevision())
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-AgentIsland-Cache", "hit")
	w.WriteHeader(http.StatusOK)
	// The stored answer is the redacted bytes that went upstream, so a hit that
	// skipped the restore would hand this client placeholders for values it
	// never sent, and the secrets would never come back.
	answer := found.Answer
	if restore.Active() {
		answer = restoreJSON(answer, restore)
	}
	if _, err := w.Write(answer); err != nil {
		return true
	}
	// The usage is the one the stored answer cost upstream. Recording it is
	// what makes "how much did the cache save" answerable from the journal: a
	// hit spends nothing now, but the saving is exactly the call it avoided.
	// Empty usage stays empty: an unrecorded figure must not read as zero.
	_ = s.ledger.WriteIntent(ledger.Intent{ID: id, RequestID: requestID, AtMS: s.now().UnixMilli(), Token: token, Model: model, Upstream: cacheUpstream, Project: claim.project, GroupID: claim.groupID})
	_ = s.ledger.WriteResult(ledger.Result{ID: id, Status: ledger.StatusOK, DurationMS: 0,
		Usage: s.cache.Usage(key, s.cacheRevision())})
	return true
}

// storeCache keeps an answer for later, when the cache is on and the reply was
// complete. Only a successful, fully converted answer is stored: a partial or
// streamed reply is not the answer to the request.
func (s *Server) storeCache(key gateway.CacheKey, answer []byte, ok bool, usage map[string]int64) {
	if s.cache == nil || !ok {
		return
	}
	s.cache.StoreWithUsage(key, answer, s.cacheRevision(), s.now().UnixMilli(), usage)
}

// buildCache returns the cache the config declares, or nil when it is off.
func buildCache(cfg config.Config) *gateway.Cache {
	if !cfg.Cache.Enabled {
		return nil
	}
	return gateway.NewCache(cfg.Cache.Policy())
}

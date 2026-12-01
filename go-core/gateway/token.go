package gateway

import (
	"errors"
	"strings"
	"time"
)

// TokenPolicy is the four-way limit a gateway token carries: how much it may
// spend, when it expires, which models it may name, and which clients may use
// it. Only the hash of the token itself is ever stored; these fields describe
// the right to use it, not the secret.
type TokenPolicy struct {
	ID string
	// Budget is the total token allowance. Zero means "not declared" and is
	// distinct from "exhausted": an undeclared budget is not a budget of 0.
	Budget uint64
	// Used is what the ledger has already recorded for this token.
	Used uint64
	// ExpiresAtMS is the wall-clock expiry. Zero means "never expires".
	ExpiresAtMS int64
	// AllowModels is the model allow-list. "*" allows everything.
	AllowModels []string
	// AllowIPs is the client allow-list. Empty means "not declared", which is
	// not the same as "no client allowed".
	AllowIPs []string
	// Group is the billing group the token belongs to.
	Group string
	// Project is the operator-declared billing project. The server freezes it
	// into the ledger at request time so a later config change cannot move an
	// earlier request to another project.
	Project string
}

// The token refusal codes. They are stable and name the reason, never the
// secret or the client's address.
const (
	TokenUnknown        = "token_unknown"
	TokenExpired        = "token_expired"
	TokenBudgetExceeded = "token_budget_exceeded"
	// GroupBudgetExceeded reports that the shared allowance of the token's
	// group is spent. It is a separate code from the token's own budget: the
	// caller has to know which limit to raise.
	GroupBudgetExceeded = "group_budget_exceeded"
	// RouteBudgetExceeded reports that the shared allowance of the route is
	// spent. It is separate from the token's and the group's codes: the
	// operator has to know which of the three limits to raise.
	RouteBudgetExceeded = "route_budget_exceeded"
	TokenModelDenied    = "token_model_denied"
	TokenAddressDenied  = "token_address_denied"
)

// TokenRefusal is the reason a token may not serve a request.
type TokenRefusal struct {
	Code string
}

func (e *TokenRefusal) Error() string { return e.Code }

// Allows reports whether the token may serve this request right now.
//
// Order matters for the operator: an expired token is reported as expired even
// if the model would also be denied, because expiry is the thing they have to
// fix. A budget that is undeclared (0) is never exceeded; a declared budget is
// compared against what the ledger recorded, and the comparison refuses when
// the spend has reached the allowance rather than after exceeding it, so a
// single huge request cannot slip through the boundary.
func (p TokenPolicy) Allows(model, address string, nowMS int64) error {
	if p.ExpiresAtMS != 0 && nowMS >= p.ExpiresAtMS {
		return &TokenRefusal{Code: TokenExpired}
	}
	if p.Budget != 0 && p.Used >= p.Budget {
		return &TokenRefusal{Code: TokenBudgetExceeded}
	}
	if !modelAllowed(p.AllowModels, model) {
		return &TokenRefusal{Code: TokenModelDenied}
	}
	if !addressAllowed(p.AllowIPs, address) {
		return &TokenRefusal{Code: TokenAddressDenied}
	}
	return nil
}

func modelAllowed(list []string, model string) bool {
	if len(list) == 0 {
		// No allow-list declared keeps the pre-existing meaning: the route
		// lookup decides. A token is not silently denied everything.
		return true
	}
	for _, allowed := range list {
		if allowed == "*" || allowed == model {
			return true
		}
	}
	return false
}

// addressAllowed compares the client address against the declared list.
//
// Two forms are accepted, and nothing else: an exact address (with or without
// its port), or a range written with a trailing dot such as "10.0.0." . A
// trailing dot is the marker because a trailing colon would be a port, and a
// bare "10.0.0.1" must not admit "10.0.0.10" — that is the string-prefix
// accident this shape exists to prevent.
func addressAllowed(list []string, address string) bool {
	if len(list) == 0 {
		return true
	}
	host := address
	if index := strings.LastIndex(host, ":"); index > 0 && !strings.Contains(host[index:], "]") {
		host = host[:index]
	}
	for _, allowed := range list {
		entry := strings.TrimSpace(allowed)
		if entry == "" {
			continue
		}
		if strings.HasSuffix(entry, ".") {
			prefix := strings.TrimSuffix(entry, ".")
			if prefix != "" && (host == prefix || strings.HasPrefix(host, entry)) {
				return true
			}
			continue
		}
		if entry == address || entry == host {
			return true
		}
	}
	return false
}

// Remaining reports what is left of a declared budget. A token without a budget
// reports "not declared" rather than 0, so a usage page can tell the two apart.
func (p TokenPolicy) Remaining() (uint64, bool) {
	if p.Budget == 0 {
		return 0, false
	}
	if p.Used >= p.Budget {
		return 0, true
	}
	return p.Budget - p.Used, true
}

// Expired reports whether the token's own clock has run out.
func (p TokenPolicy) Expired(nowMS int64) bool {
	return p.ExpiresAtMS != 0 && nowMS >= p.ExpiresAtMS
}

// TokenRefusalOf returns the refusal carried by err, if any.
func TokenRefusalOf(err error) (*TokenRefusal, bool) {
	var refusal *TokenRefusal
	if errors.As(err, &refusal) {
		return refusal, true
	}
	return nil, false
}

// ParseExpiry reads an expiry the way a configuration writes it: either an
// RFC 3339 timestamp or a date. Anything else is refused rather than guessed.
func ParseExpiry(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if when, err := time.Parse(layout, trimmed); err == nil {
			return when.UnixMilli(), nil
		}
	}
	return 0, errors.New("gateway: expiry must be RFC 3339 or a date")
}

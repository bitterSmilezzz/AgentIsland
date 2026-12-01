package config

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"

	"agentisland.local/core/gateway"
	"agentisland.local/core/redact"
)

// KeyResolver reports whether a credential reference exists.
type KeyResolver interface{ Has(ref string) bool }

// Validate collects every field problem at once so a preview can show the whole list.
// A nil resolver skips the existence check (Decode uses that).
func Validate(cfg Config, keys KeyResolver) error {
	var problems []Invalid
	add := func(path, reason string) { problems = append(problems, Invalid{path, reason}) }

	if cfg.SchemaVersion != SchemaVersion {
		return fmt.Errorf("%w: %d", ErrUnsupportedSchema, cfg.SchemaVersion)
	}
	validateListen(cfg.Listen, add)
	validateUpstreams(cfg, keys, add)
	validateTokens(cfg, add)
	validateGroups(cfg, add)
	validateRoutes(cfg, add)
	validateRouting(cfg, add)
	// Every name that lands in a ledger record is bounded in one place.
	validateNames(cfg, add)
	validatePrices(cfg, add)
	validateGovernance(cfg, add)
	validateCache(cfg, add)
	validateRedaction(cfg.Redaction, add)

	if len(problems) > 0 {
		sort.Slice(problems, func(i, j int) bool { return problems[i].Path < problems[j].Path })
		msgs := make([]string, 0, len(problems))
		for _, p := range problems {
			msgs = append(msgs, p.Path+": "+p.Reason)
		}
		return fmt.Errorf("%w: %s", ErrInvalid, strings.Join(msgs, "; "))
	}
	return nil
}

func validateListen(l Listen, add func(string, string)) {
	if l.Port < 1 || l.Port > 65535 {
		add("listen.port", "must be 1..65535")
	}
	if l.Host == "" {
		add("listen.host", "must be set (loopback only)")
		return
	}
	ip := net.ParseIP(l.Host)
	if ip == nil {
		add("listen.host", "must be an IP literal, not a hostname")
		return
	}
	if !ip.IsLoopback() {
		add("listen.host", "must be loopback (127.0.0.1 or ::1); exposure is not supported")
	}
}

// MaxAccountBytes bounds the billing account label by its JSON-encoded size.
//
// Counting characters is not enough: a four-byte rune, a quote or a backslash
// doubles, a control character becomes six bytes, and U+2028/U+2029 are escaped
// too. The bound is therefore measured on the encoded value, which is exactly
// what the journal stores.
//
// This bounds the label alone. Other Intent fields (model, upstream, project,
// tags) are operator configuration too and are not bounded here — the record
// size claim below holds for the account field only.
const MaxAccountBytes = 300

// encodedLen reports the byte length a string occupies inside a JSON record,
// including the quotes json.Marshal writes around it. Escaping is what makes
// character counting wrong: one character can cost six bytes.
func encodedLen(value string) int {
	line, err := json.Marshal(value)
	if err != nil {
		return len(value) + 2
	}
	return len(line) - 2
}

func validateUpstreams(cfg Config, keys KeyResolver, add func(string, string)) {
	seen := map[string]bool{}
	for i, u := range cfg.Upstreams {
		path := fmt.Sprintf("upstreams[%d]", i)
		if strings.TrimSpace(u.Name) == "" {
			add(path+".name", "must not be empty")
		} else if seen[u.Name] {
			add(path+".name", "duplicate upstream name "+u.Name)
		} else {
			seen[u.Name] = true
		}
		if err := validateBaseURL(u.BaseURL); err != nil {
			add(path+".base_url", err.Error())
		}
		if u.AuthRef == "" {
			add(path+".auth_ref", "must reference a credential; plaintext secrets are not accepted")
		} else if !validAuthRef(u.AuthRef) {
			add(path+".auth_ref", "must start with KEYCHAIN: or ENV:")
		} else if keys != nil && !keys.Has(u.AuthRef) {
			add(path+".auth_ref", "references a credential that does not exist")
		}
		if strings.TrimSpace(u.Account) != "" {
			if strings.ContainsAny(u.Account, "\n\r\t") {
				add(path+".account", "must be a single-line label")
			}
			// The label is frozen into every ledger record. MaxAccountRunes
			// keeps a fully populated record inside MaxRecordBytes even when
			// every label character costs three bytes.
			if size := encodedLen(u.Account); size > MaxAccountBytes {
				add(path+".account", fmt.Sprintf("must encode to at most %d bytes, got %d", MaxAccountBytes, size))
			}
		}
		if len(u.Models) == 0 && u.ModelsAt == "" {
			add(path+".models", "declare models or models_from")
		}
		switch u.Protocol {
		case "", gateway.ProtocolChat, gateway.ProtocolMessages, gateway.ProtocolResponses, gateway.ProtocolGemini:
		default:
			add(path+".protocol", "must be chat/messages/responses/gemini")
		}
	}
}

// validateBaseURL rejects hosts that could reach the local network or metadata services.
func validateBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("must be an absolute URL")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("scheme must be http or https")
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme == "http" && !isLoopbackHost(host) {
		return fmt.Errorf("plaintext http is only allowed for loopback hosts")
	}
	for _, blocked := range []string{"169.254.169.254", "metadata.google.internal"} {
		if host == blocked {
			return fmt.Errorf("cloud metadata endpoint is not allowed")
		}
	}
	if ip := net.ParseIP(host); ip != nil && !ip.IsLoopback() {
		if ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
			return fmt.Errorf("private, link-local or unspecified upstream hosts are not allowed")
		}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func validAuthRef(ref string) bool {
	return strings.HasPrefix(ref, "KEYCHAIN:") || strings.HasPrefix(ref, "ENV:")
}

func validateTokens(cfg Config, add func(string, string)) {
	seen := map[string]bool{}
	for i, t := range cfg.Tokens {
		path := fmt.Sprintf("tokens[%d]", i)
		if strings.TrimSpace(t.ID) == "" {
			add(path+".id", "must not be empty")
		} else if seen[t.ID] {
			add(path+".id", "duplicate token id "+t.ID)
		} else {
			seen[t.ID] = true
		}
		if !strings.HasPrefix(t.Hash, "sha256:") || len(t.Hash) <= len("sha256:") {
			add(path+".hash", "must be sha256:<hex>; the token itself is never stored")
		}
		if _, err := gateway.ParseExpiry(t.ExpiresAt); err != nil {
			add(path+".expires_at", "must be an RFC 3339 timestamp or a date")
		}
		for j, address := range t.AllowIPs {
			if strings.TrimSpace(address) == "" {
				add(fmt.Sprintf("%s.allow_ips[%d]", path, j), "must not be empty")
			}
		}
	}
}

// validateGroups checks the shared allowances: a group needs a name and the
// name must be unique.
//
// A token may name a group that is not declared here. That is not an error:
// before this feature the group field was only a billing label, and an
// undeclared group simply carries no shared cap — which is a different thing
// from a group whose cap is spent. Refusing it would break every config that
// used the label for billing alone.
func validateGroups(cfg Config, add func(string, string)) {
	seen := map[string]bool{}
	for i, g := range cfg.Groups {
		path := fmt.Sprintf("groups[%d]", i)
		if strings.TrimSpace(g.Name) == "" {
			add(path+".name", "must not be empty")
		} else if seen[g.Name] {
			add(path+".name", "duplicate group name "+g.Name)
		} else {
			seen[g.Name] = true
		}
	}
}

func validateRoutes(cfg Config, add func(string, string)) {
	upstreams := map[string]bool{}
	for _, u := range cfg.Upstreams {
		upstreams[u.Name] = true
	}
	strategies := map[gateway.Strategy]bool{}
	for _, s := range gateway.AllStrategies() {
		strategies[s] = true
	}
	seen := map[string]bool{}
	for i, r := range cfg.Routes {
		path := fmt.Sprintf("routes[%d]", i)
		if strings.TrimSpace(r.Model) == "" {
			add(path+".model", "must not be empty")
		} else if seen[r.Model] {
			add(path+".model", "duplicate route for "+r.Model)
		} else {
			seen[r.Model] = true
		}
		if !strategies[r.Strategy] {
			add(path+".strategy", "must be one of smart/order/rotate/usage/pace/weight")
		}
		if len(r.Members) == 0 {
			add(path+".members", "must name at least one upstream")
		}
		members := map[string]bool{}
		for j, m := range r.Members {
			at := fmt.Sprintf("%s.members[%d]", path, j)
			switch {
			case strings.TrimSpace(m) == "":
				add(at, "must not be empty")
			case !upstreams[m]:
				// A candidate that names no declared upstream would fail at
				// request time with nothing selected, so it is refused here.
				add(at, "unknown upstream "+m)
			case members[m]:
				add(at, "duplicate member "+m)
			default:
				members[m] = true
			}
		}
		attributes := map[string]bool{}
		for j, a := range r.Candidates {
			at := fmt.Sprintf("%s.candidates[%d]", path, j)
			switch {
			case strings.TrimSpace(a.Name) == "":
				add(at+".name", "must not be empty")
			case !members[a.Name]:
				// Attributes for a member the route does not list would
				// describe a candidate that never runs.
				add(at+".name", "names a member the route does not list: "+a.Name)
			case attributes[a.Name]:
				add(at+".name", "duplicate attributes for "+a.Name)
			case a.Model != "" && a.Model == r.Model:
				// An override that names the route's own model changes nothing
				// while looking like it does. Refusing it keeps a configuration
				// from claiming a distinction it does not make.
				add(at+".model", "repeats the route model; leave it empty to mean the same thing")
			default:
				attributes[a.Name] = true
			}
			// Weight 0 would give the member no share while looking active:
			// pause is the way to take a candidate out, so 0 is refused.
			if a.Weight != nil && *a.Weight == 0 {
				add(at+".weight", "must be >= 1; leave it out or pause the member")
			}
		}
	}
}

func validateRedaction(r Redaction, add func(string, string)) {
	known := redact.DefaultPolicies()
	for kind, policy := range r.Policies {
		path := fmt.Sprintf("redaction.policies.%s", kind)
		if _, ok := known[kind]; !ok {
			add(path, "unknown entity kind")
			continue
		}
		switch policy {
		case redact.PolicyOff, redact.PolicyMask, redact.PolicyPseudonym:
		default:
			add(path, "must be off/mask/pseudonym")
		}
	}
}

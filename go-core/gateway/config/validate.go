package config

import (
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
	validateRoutes(cfg, add)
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
		if len(u.Models) == 0 && u.ModelsAt == "" {
			add(path+".models", "declare models or models_from")
		}
		switch u.Protocol {
		case "", gateway.ProtocolChat, gateway.ProtocolMessages, gateway.ProtocolResponses:
		case gateway.ProtocolGemini:
			add(path+".protocol", "gemini adapter is not wired yet; use chat/messages/responses")
		default:
			add(path+".protocol", "must be chat/messages/responses")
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
		for j, m := range r.Members {
			if !upstreams[m] {
				add(fmt.Sprintf("%s.members[%d]", path, j), "unknown upstream "+m)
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

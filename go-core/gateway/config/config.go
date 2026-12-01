// Package config owns the gateway configuration file: schema validation,
// a change preview, atomic publication, and a one-way migration chain.
// Credentials are referenced (auth_ref), never stored here.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"

	"agentisland.local/core/gateway"
	"agentisland.local/core/redact"
)

const SchemaVersion = 1

var ErrUnsupportedSchema = errors.New("config: unsupported schema_version")
var ErrInvalid = errors.New("config: invalid")

type Invalid struct{ Path, Reason string }

func (i Invalid) Error() string { return "config: " + i.Path + ": " + i.Reason }

type Config struct {
	SchemaVersion int        `yaml:"schema_version"`
	Listen        Listen     `yaml:"listen"`
	Upstreams     []Upstream `yaml:"upstreams"`
	Tokens        []Token    `yaml:"tokens"`
	// Groups are shared allowances. A token declares the group it belongs to
	// and the group carries one budget that all its tokens draw from, so a
	// team can be capped in total rather than per token.
	Groups []Group `yaml:"groups,omitempty"`
	Routes []Route `yaml:"routes"`
	// Routing is the optional facts-based block: aliases and rules. A config
	// that declares neither keeps the plain "the model names a route" meaning.
	Routing RoutingRules `yaml:"routing,omitempty"`
	// Currency is the unit the price table and the bill are expressed in. The
	// amounts are integer micro-units of this currency, so a bill without a
	// declared currency is a number nobody can act on. Empty means "not
	// declared", never a guess at USD.
	Currency string `yaml:"currency,omitempty"`
	// Prices is the billing table. An empty table bills nothing and says so,
	// which is not the same as billing zero.
	Prices []gateway.Price `yaml:"prices,omitempty"`
	// PriceHistory holds earlier price tables with the instant each took effect.
	// The base Prices table is the current one; a request whose time predates
	// every declared version has no known price and is listed as unpriced rather
	// than silently repriced at today's rates.
	PriceHistory []gateway.PriceVersion `yaml:"price_history,omitempty"`
	Redaction    Redaction              `yaml:"redaction"`
	// Governance is the transform plane. It is off unless declared, and a
	// disabled plane runs nothing even when stages are listed.
	Governance gateway.Governance `yaml:"governance,omitempty"`
	// Cache is the exact-answer cache. Off unless declared.
	Cache Cache `yaml:"cache,omitempty"`
}

type Listen struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
}

type Upstream struct {
	Name string `yaml:"name"`
	// Account is the operator-declared billing account for these credentials.
	// It is a label, never the secret: the secret stays behind auth_ref. Empty
	// means the operator declared none, which the bill reports as unassigned
	// rather than guessing from the upstream name.
	Account  string           `yaml:"account,omitempty"`
	BaseURL  string           `yaml:"base_url"`
	AuthRef  string           `yaml:"auth_ref"`
	Models   []string         `yaml:"models"`
	ModelsAt string           `yaml:"models_from"`
	Protocol gateway.Protocol `yaml:"protocol,omitempty"`
}

// ProtocolOf returns the upstream wire protocol. An omitted protocol means
// Chat so configurations written before the field existed keep their meaning.
func ProtocolOf(u Upstream) gateway.Protocol {
	if u.Protocol == "" {
		return gateway.ProtocolChat
	}
	return u.Protocol
}

// Group is a shared allowance for the tokens that name it.
//
// The budget is the group's total, not a per-token one: several tokens draw
// from the same pool. A token whose group is not declared here has no shared
// cap, which is different from a group with a spent cap.
type Group struct {
	Name   string `yaml:"name"`
	Budget uint64 `yaml:"budget,omitempty"`
}

type Token struct {
	ID          string   `yaml:"id"`
	Hash        string   `yaml:"hash"`
	AllowModels []string `yaml:"allow_models"`
	// The remaining B4 limits. They are optional: a config written before
	// them keeps the meaning it had (no expiry, no budget, no address list).
	Budget    uint64   `yaml:"budget,omitempty"`
	ExpiresAt string   `yaml:"expires_at,omitempty"`
	AllowIPs  []string `yaml:"allow_ips,omitempty"`
	Group     string   `yaml:"group,omitempty"`
	// Project is the operator-declared billing project. It is frozen into the
	// ledger at request time: changing a token's project later must not rewrite
	// the project an earlier request was charged to.
	Project string `yaml:"project,omitempty"`
}

// Policy turns a configured token into the decision shape the gateway applies.
// An unreadable expiry is a load-time error, never a silently ignored limit.
func (t Token) Policy(used uint64) (gateway.TokenPolicy, error) {
	expires, err := gateway.ParseExpiry(t.ExpiresAt)
	if err != nil {
		return gateway.TokenPolicy{}, err
	}
	return gateway.TokenPolicy{
		ID: t.ID, Budget: t.Budget, Used: used, ExpiresAtMS: expires,
		AllowModels: t.AllowModels, AllowIPs: t.AllowIPs, Group: t.Group,
		Project: t.Project,
	}, nil
}

type Route struct {
	Model string `yaml:"model"`
	// Budget caps what this route may spend in total, across every token that
	// names it. Zero means "not declared", which is distinct from "spent": a
	// route without a budget is unlimited, not empty.
	Budget     uint64              `yaml:"budget,omitempty"`
	Strategy   gateway.Strategy    `yaml:"strategy"`
	Members    []string            `yaml:"members"`
	Conditions []gateway.Condition `yaml:"conditions"`
	// Candidates carries the optional weight and pause attributes of members,
	// keyed by name. A route with no attributes keeps the plain
	// `members: [name]` form, and an entry that is left out keeps the
	// strategy default: weight 1, not paused.
	Candidates []CandidateAttributes `yaml:"candidates,omitempty"`
	// Subgroups declares nested groups this route's members may name. A member
	// that names a declared subgroup is expanded at load time into its leaves,
	// so selection still works on a flat candidate list: the strategies, the
	// weight distribution and the billing were all written for one level.
	//
	// The expansion is where a cycle or an over-deep nest is refused — at load,
	// never at request time (gateway.ValidateGroup).
	Subgroups map[string][]CandidateAttributes `yaml:"subgroups,omitempty"`
}

// CandidateAttributes is one member's declared selection attributes. It is
// the same shape gateway.Candidate already defines, restricted to the values a
// configuration may set: health, usage and issued counts are runtime readings
// and must not be declarable.
//
// Weight is relative and only the weight strategy reads it; a nil weight
// counts as 1. Paused takes the member out of selection. Neither field is a
// second source of truth — the strategy still decides; these only describe the
// candidate it decides about.
type CandidateAttributes struct {
	Name   string  `yaml:"name"`
	Weight *uint32 `yaml:"weight,omitempty"`
	Paused bool    `yaml:"paused,omitempty"`
	// Model lets one member serve this route under a different upstream model
	// name. A route is one client-visible name; the upstreams behind it often
	// spell that model differently (a pinned snapshot, a vendor prefix), and
	// without this field every member must accept the route's exact name.
	//
	// Empty keeps the original behaviour: the route's model is what the member
	// receives. It is not a second source of truth about which model answers —
	// the route still decides what the client asked for.
	Model string `yaml:"model,omitempty"`
}

// ResolvedCandidates returns the route's members in declaration order with
// their declared attributes applied. Runtime readings stay zero and unknown
// here; the server fills them from what it observes.
func (r Route) ResolvedCandidates() []gateway.Candidate {
	attrs := make(map[string]CandidateAttributes, len(r.Candidates))
	for _, a := range r.Candidates {
		attrs[a.Name] = a
	}
	out := make([]gateway.Candidate, 0, len(r.Members))
	for _, name := range r.Members {
		candidate := gateway.Candidate{Name: name}
		if a, ok := attrs[name]; ok {
			candidate.Weight, candidate.Paused = a.Weight, a.Paused
			candidate.Model = a.Model
		}
		out = append(out, candidate)
	}
	return out
}

type Redaction struct {
	Enabled  bool                          `yaml:"enabled"`
	Policies map[redact.Kind]redact.Policy `yaml:"policies"`
	// MappingRef is where the placeholder mapping is sealed. Empty means
	// in-memory only, which is the honest default for one conversation: a
	// mapping that is never persisted cannot leak to disk, and a reply in the
	// same request still restores from memory.
	//
	// It is an ENV: or KEYCHAIN: reference, the same two kinds the upstream
	// credentials use. A third way to hold a key would be one more place to get
	// wrong.
	MappingRef string `yaml:"mapping_ref,omitempty"`
}

func Default() Config {
	return Config{
		SchemaVersion: SchemaVersion,
		Listen:        Listen{Host: "127.0.0.1", Port: 3425},
		Redaction:     Redaction{Enabled: true, Policies: redact.DefaultPolicies()},
	}
}

// Decode parses strictly: unknown fields are rejected, and validation
// collects all problems at once.
func Decode(data []byte) (Config, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("config: decode: %w", err)
	}
	// Groups are expanded before validation: what validate.go sees must be the
	// flat member list the rest of the build runs on, or it would accept a
	// member name that only exists as a group.
	expanded, err := ExpandGroups(cfg)
	if err != nil {
		return Config{}, err
	}
	cfg = expanded
	if err := Validate(cfg, nil); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Describe returns a short human label for a config (no secrets).
func Describe(cfg Config) string {
	return fmt.Sprintf("schema=%d listen=%s:%d upstreams=%d tokens=%d routes=%d redaction=%t",
		cfg.SchemaVersion, cfg.Listen.Host, cfg.Listen.Port,
		len(cfg.Upstreams), len(cfg.Tokens), len(cfg.Routes), cfg.Redaction.Enabled)
}

// Revision is the identity of a whole configuration: a change in any field that
// can change an answer changes the value. Describe cannot serve this purpose —
// it counts collections, so swapping an upstream URL or changing a route
// strategy keeps the same label while the answers differ.
//
// The value is a digest, not the content: it may appear in cache keys and
// ledger ids, and those must not carry credentials. Encode already omits
// nothing sensitive beyond references, so hashing its bytes is enough.
func Revision(cfg Config) string {
	data, err := Encode(cfg)
	if err != nil {
		// Encoding a validated config does not fail; if it ever does, a
		// distinct value is safer than silently reusing the previous one.
		return "unencodable"
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Summary is the non-sensitive state used in previews and health replies.
func Summary(cfg Config) string {
	return strings.TrimSpace(Describe(cfg))
}

// ExpandGroups replaces members that name a declared subgroup with that
// subgroup's leaves, recursively.
//
// Nesting is expanded at load time so everything downstream keeps working on a
// flat candidate list: the six strategies, the weight distribution and the
// billing all assume one level, and teaching each of them about depth would put
// the same rule in six places.
//
// A member that names neither a declared subgroup nor an upstream is left alone:
// validate.go refuses it with its own message, which is more specific than
// anything this function could say.
func ExpandGroups(cfg Config) (Config, error) {
	for index, route := range cfg.Routes {
		if len(route.Subgroups) == 0 {
			continue
		}
		expanded, err := expandRoute(route)
		if err != nil {
			return Config{}, fmt.Errorf("routes[%s].subgroups: %w", route.Model, err)
		}
		cfg.Routes[index].Members = expanded
	}
	return cfg, nil
}

// expandRoute flattens one route's members against its declared subgroups.
func expandRoute(route Route) ([]string, error) {
	resolver := func(name string) []gateway.Member {
		attributes, ok := route.Subgroups[name]
		if !ok {
			// A leaf: the member is an upstream name.
			leaf := gateway.Candidate{Name: name}
			return []gateway.Member{{Kind: gateway.MemberLeaf, Leaf: &leaf}}
		}
		members := make([]gateway.Member, 0, len(attributes))
		for _, attribute := range attributes {
			if _, nested := route.Subgroups[attribute.Name]; nested {
				members = append(members, gateway.Member{Kind: gateway.MemberGroup, Group: attribute.Name})
				continue
			}
			leaf := gateway.Candidate{Name: attribute.Name, Weight: attribute.Weight, Paused: attribute.Paused, Model: attribute.Model}
			members = append(members, gateway.Member{Kind: gateway.MemberLeaf, Leaf: &leaf})
		}
		return members
	}
	edges := func(name string) []string {
		attributes, ok := route.Subgroups[name]
		if !ok {
			return nil
		}
		out := make([]string, 0, len(attributes))
		for _, attribute := range attributes {
			out = append(out, attribute.Name)
		}
		return out
	}
	flat := make([]string, 0, len(route.Members))
	// Deduplication has to span every member of the route, not just the leaves
	// inside one group: a model that sits in two declared subgroups would
	// otherwise take two shares and quietly double the weight the operator
	// wrote down. FlattenGroup deduplicates within one root, so the cross-root
	// case is this loop's job.
	seen := make(map[string]bool, len(route.Members))
	add := func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		flat = append(flat, name)
	}
	for _, member := range route.Members {
		if _, ok := route.Subgroups[member]; !ok {
			add(member)
			continue
		}
		leaves, err := gateway.FlattenGroup(member, resolver, edges, gateway.MaxGroupDepth)
		if err != nil {
			return nil, err
		}
		for _, leaf := range leaves {
			add(leaf.Name)
		}
	}
	return flat, nil
}

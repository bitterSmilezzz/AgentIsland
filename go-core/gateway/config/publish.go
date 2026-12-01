package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"agentisland.local/core/redact"
)

// Diff is one visible change between two configurations.
type Diff struct {
	Path   string
	Before string
	After  string
}

// Preview shows a human-readable, deterministic diff. It never publishes.
func Preview(current, next Config) []Diff {
	a := flatten(current)
	b := flatten(next)
	keys := make([]string, 0, len(a)+len(b))
	seen := map[string]bool{}
	for k := range a {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range b {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []Diff
	for _, k := range keys {
		av, aok := a[k]
		bv, bok := b[k]
		switch {
		case aok && bok && av == bv:
			continue
		case aok && bok:
			out = append(out, Diff{k, av, bv})
		case bok:
			out = append(out, Diff{k, "", bv})
		default:
			out = append(out, Diff{k, av, ""})
		}
	}
	return out
}

// flatten converts a config to stable dotted paths. auth_ref values are kept
// as references; no credential material ever lives in a Config.
func flatten(cfg Config) map[string]string {
	out := map[string]string{}
	out["schema_version"] = fmt.Sprint(cfg.SchemaVersion)
	// The currency is part of what a price change means: the same numbers in
	// another unit are a different charge.
	out["currency"] = cfg.Currency
	out["listen.host"] = cfg.Listen.Host
	out["listen.port"] = fmt.Sprint(cfg.Listen.Port)
	for i, u := range cfg.Upstreams {
		p := fmt.Sprintf("upstreams[%d]", i)
		out[p+".name"] = u.Name
		out[p+".base_url"] = u.BaseURL
		out[p+".auth_ref"] = u.AuthRef
		out[p+".models"] = strings.Join(u.Models, ",")
		out[p+".models_from"] = u.ModelsAt
		out[p+".protocol"] = string(ProtocolOf(u))
	}
	for i, t := range cfg.Tokens {
		p := fmt.Sprintf("tokens[%d]", i)
		out[p+".id"] = t.ID
		out[p+".hash"] = t.Hash
		out[p+".allow_models"] = strings.Join(t.AllowModels, ",")
		// The remaining token fields are part of the accepted change. A preview
		// that did not show them made the publish look like a no-op, and the
		// audit then dropped the record because its diff was empty: the change
		// was applied and the trail said nothing happened.
		out[p+".budget"] = fmt.Sprint(t.Budget)
		out[p+".expires_at"] = t.ExpiresAt
		out[p+".allow_ips"] = strings.Join(t.AllowIPs, ",")
		out[p+".group"] = t.Group
		out[p+".project"] = t.Project
	}
	for i, group := range cfg.Groups {
		p := fmt.Sprintf("groups[%d]", i)
		out[p+".name"] = group.Name
		out[p+".budget"] = fmt.Sprint(group.Budget)
	}
	for i, r := range cfg.Routes {
		p := fmt.Sprintf("routes[%d]", i)
		out[p+".model"] = r.Model
		out[p+".strategy"] = string(r.Strategy)
		out[p+".budget"] = fmt.Sprint(r.Budget)
		out[p+".members"] = strings.Join(r.Members, ",")
		out[p+".conditions"] = fmt.Sprintf("%d", len(r.Conditions))
		for j, a := range r.Candidates {
			q := fmt.Sprintf("%s.candidates[%d]", p, j)
			out[q+".name"] = a.Name
			if a.Weight == nil {
				out[q+".weight"] = ""
			} else {
				out[q+".weight"] = fmt.Sprint(*a.Weight)
			}
			out[q+".paused"] = fmt.Sprint(a.Paused)
		}
	}
	// Prices and their history decide what a request costs. Leaving them out of
	// the preview meant a price change could be published with an empty diff,
	// which is the one change an operator most needs to see.
	for i, price := range cfg.Prices {
		p := fmt.Sprintf("prices[%d]", i)
		out[p+".model"] = price.Model
		out[p+".input_per_m"] = fmt.Sprint(price.InputPerM)
		out[p+".cached_input_per_m"] = fmt.Sprint(price.CachedInputPerM)
		out[p+".cache_write_per_m"] = fmt.Sprint(price.CacheWritePerM)
		out[p+".output_per_m"] = fmt.Sprint(price.OutputPerM)
		out[p+".reasoning_per_m"] = fmt.Sprint(price.ReasoningPerM)
	}
	for i, version := range cfg.PriceHistory {
		p := fmt.Sprintf("price_history[%d]", i)
		out[p+".effective_at_ms"] = fmt.Sprint(version.EffectiveAtMS)
		for j, price := range version.Prices {
			q := fmt.Sprintf("%s.prices[%d]", p, j)
			out[q+".model"] = price.Model
			out[q+".input_per_m"] = fmt.Sprint(price.InputPerM)
			out[q+".cached_input_per_m"] = fmt.Sprint(price.CachedInputPerM)
			out[q+".cache_write_per_m"] = fmt.Sprint(price.CacheWritePerM)
			out[q+".output_per_m"] = fmt.Sprint(price.OutputPerM)
			out[q+".reasoning_per_m"] = fmt.Sprint(price.ReasoningPerM)
		}
	}
	for i, alias := range cfg.Routing.Aliases {
		p := fmt.Sprintf("routing.aliases[%d]", i)
		out[p+".name"] = alias.Name
		out[p+".model"] = alias.Model
	}
	for i, rule := range cfg.Routing.Rules {
		p := fmt.Sprintf("routing.rules[%d]", i)
		out[p+".name"] = rule.Name
		out[p+".target"] = rule.Target
		out[p+".conditions"] = fmt.Sprint(len(rule.Conditions))
	}
	out["cache.enabled"] = fmt.Sprint(cfg.Cache.Enabled)
	out["cache.max_entries"] = fmt.Sprint(cfg.Cache.MaxEntries)
	out["cache.max_answer_bytes"] = fmt.Sprint(cfg.Cache.MaxAnswerBytes)
	out["governance.enabled"] = fmt.Sprint(cfg.Governance.Enabled)
	for i, stage := range cfg.Governance.Stages {
		p := fmt.Sprintf("governance.stages[%d]", i)
		out[p+".name"] = stage.Name
		out[p+".point"] = stage.Point
		out[p+".kind"] = stage.Kind
		out[p+".pattern"] = stage.Pattern
		out[p+".limit"] = fmt.Sprint(stage.Limit)
	}
	out["redaction.enabled"] = fmt.Sprint(cfg.Redaction.Enabled)
	if cfg.Redaction.Policies == nil {
		return out
	}
	kinds := make([]string, 0, len(cfg.Redaction.Policies))
	for k := range cfg.Redaction.Policies {
		kinds = append(kinds, string(k))
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		out["redaction.policies."+k] = string(cfg.Redaction.Policies[redactKind(k)])
	}
	return out
}

// redactKind is a tiny alias so flatten stays import-light.
func redactKind(s string) redact.Kind { return redact.Kind(s) }

// Encode serializes deterministically for byte-stable backups and previews.
func Encode(cfg Config) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(cfg); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Load reads a config file and rejects unknown schema versions without
// rewriting the original bytes.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return Decode(data)
}

// Publish writes the config atomically in the same directory, fsyncs the
// staged file, then renames. The original is never overwritten in place.
func Publish(path string, cfg Config) error {
	if err := Validate(cfg, nil); err != nil {
		return err
	}
	data, err := Encode(cfg)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Backup copies the current bytes into the legacy fixed-name backup.
func Backup(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	name := filepath.Join(filepath.Dir(path), "config.backup")
	if err := writeBackup(name, data); errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("config: backup already exists at %s; move it aside first", name)
	} else if err != nil {
		return "", err
	}
	return name, nil
}

// writeBackup makes complete, synced bytes visible under an unused name.
func writeBackup(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".gateway-backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Link(file.Name(), path)
}

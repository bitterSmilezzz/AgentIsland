package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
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
	for i, r := range cfg.Routes {
		p := fmt.Sprintf("routes[%d]", i)
		out[p+".model"] = r.Model
		out[p+".strategy"] = string(r.Strategy)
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

// Backup copies the current bytes into an exclusively created file before a
// publish, so a failed migration never destroys the original.
//
// The name is exclusive on purpose: an existing config.backup is refused
// rather than overwritten, because that file is the only copy of the bytes
// from before an earlier change. Callers that publish repeatedly archive the
// previous backup first (see ArchiveBackup).
func Backup(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := filepath.Join(dir, "config.backup")
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("config: backup already exists at %s; move it aside first", name)
	}
	if err != nil {
		return "", err
	}
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return "", err
	}
	return name, f.Close()
}

// ArchiveBackup moves the current config.backup aside to the next free
// config.backup.N. It is what a second publish needs: Backup stays exclusive
// so it can never overwrite the only copy of earlier bytes, while the caller
// that publishes repeatedly still gets a free name.
//
// The move is a rename, so it either happens or it does not: a reader never
// sees a half-written backup, and a crash cannot leave both names occupied by
// different content.
func ArchiveBackup(dir string) (string, error) {
	current := filepath.Join(dir, "config.backup")
	if _, err := os.Stat(current); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	// Prune first: a directory that already holds more generations than the
	// retention window (written by an earlier build, or by hand) must not be
	// able to block a publish. Then a free name is guaranteed to exist.
	pruneBackups(dir)
	name, err := freeBackupName(dir)
	if err != nil {
		return "", err
	}
	if err := os.Rename(current, name); err != nil {
		return "", err
	}
	return name, nil
}

// MaxBackupGenerations is how many archived generations are kept. Keeping
// every generation would make the count grow without bound, which eventually
// blocks publication outright: the name search runs out. Keeping a bounded set
// of recent generations is what an operator can actually use when a change
// needs to be undone, and it costs a fixed amount of disk.
const MaxBackupGenerations = 20

// freeBackupName returns the first unused config.backup.N. It stays inside the
// retention window, so an exhausted run of names can never be reported: the
// oldest generation is pruned below to keep at least one free slot.
func freeBackupName(dir string) (string, error) {
	for n := 1; n <= MaxBackupGenerations+1; n++ {
		name := filepath.Join(dir, "config.backup."+strconv.Itoa(n))
		if _, err := os.Stat(name); errors.Is(err, os.ErrNotExist) {
			return name, nil
		}
	}
	return "", fmt.Errorf("config: no free backup name in %s", dir)
}

// pruneBackups deletes the oldest archived generations so at most
// MaxBackupGenerations remain. A generation that cannot be removed is left in
// place: failing a publish because one old file is read-only would trade a
// real change for housekeeping.
func pruneBackups(dir string) {
	// The set is read from the directory rather than probed inside a fixed
	// window: a directory that already holds more names than the window must
	// still be pruned down, otherwise the excess keeps blocking the name search
	// and the write path dies again.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	generations := make([]int, 0, len(entries))
	for _, entry := range entries {
		n, err := generationOf(entry.Name())
		if err != nil {
			continue
		}
		generations = append(generations, n)
	}
	sort.Ints(generations)
	for len(generations) > MaxBackupGenerations {
		oldest := generations[0]
		generations = generations[1:]
		_ = os.Remove(filepath.Join(dir, "config.backup."+strconv.Itoa(oldest)))
	}
}

// generationOf reports the N of a config.backup.N name, and an error for any
// other file so callers do not have to filter twice.
func generationOf(name string) (int, error) {
	const prefix = "config.backup."
	if !strings.HasPrefix(name, prefix) {
		return 0, fmt.Errorf("config: %s is not a backup generation", name)
	}
	return strconv.Atoi(strings.TrimPrefix(name, prefix))
}

// Package redact rewrites sensitive values in outbound text into reversible
// placeholders, so local data can be sent to a remote model without the
// identifiers themselves leaving the machine. Restore turns a reply back.
//
// The engine is dependency-free: detectors produce spans, policies decide how
// each span is rewritten, and the placeholder mapping stays local (Seal/Open
// encrypt it with a caller-supplied key; the desktop keeps that key in the
// keychain). It never logs or returns the original values on error paths.
package redact

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Kind is one detected category.
type Kind string

const (
	KindSecret   Kind = "secret"
	KindIDCard   Kind = "id_card"
	KindBankCard Kind = "bank_card"
	KindUSCC     Kind = "uscc"
	KindPhone    Kind = "phone"
	KindEmail    Kind = "email"
	KindIPv4     Kind = "ipv4"
	KindName     Kind = "person_name"
)

// Policy decides how a detected value is rewritten.
type Policy string

const (
	// PolicyOff leaves the value untouched.
	PolicyOff Policy = "off"
	// PolicyMask keeps a short prefix and suffix and drops the middle.
	PolicyMask Policy = "mask"
	// PolicyPseudonym replaces the value with a stable, restorable placeholder.
	PolicyPseudonym Policy = "pseudonym"
)

// DefaultPolicies is the conservative default: identifiers are pseudonymised
// so a reply can be restored; names stay off because dictionary matching has a
// higher false-positive rate.
func DefaultPolicies() map[Kind]Policy {
	return map[Kind]Policy{
		KindSecret:   PolicyMask,
		KindIDCard:   PolicyPseudonym,
		KindBankCard: PolicyPseudonym,
		KindUSCC:     PolicyPseudonym,
		KindPhone:    PolicyPseudonym,
		KindEmail:    PolicyPseudonym,
		KindIPv4:     PolicyPseudonym,
		KindName:     PolicyOff,
	}
}

// Config controls detection and rewriting. Zero values fall back to defaults.
type Config struct {
	Policies map[Kind]Policy
	MaskKeep int
	Format   func(Kind, int) string
}

// Match is one rewritten span in a Result.
type Match struct {
	Kind        Kind
	Value       string
	Placeholder string
}

// Result is the rewritten text plus what was rewritten (never logged raw).
type Result struct {
	Text   string
	Spans  []Match
	Counts map[Kind]int
}

// Redactor rewrites and restores one conversation's text.
type Redactor struct {
	cfg     Config
	byToken map[string]string
	byValue map[string]string
	next    map[Kind]int
}

// New builds a Redactor; nil Policies uses DefaultPolicies.
func New(cfg Config) *Redactor {
	if cfg.Policies == nil {
		cfg.Policies = DefaultPolicies()
	}
	if cfg.MaskKeep <= 0 {
		cfg.MaskKeep = 3
	}
	if cfg.Format == nil {
		cfg.Format = defaultFormat
	}
	return &Redactor{cfg: cfg, byToken: map[string]string{}, byValue: map[string]string{}, next: map[Kind]int{}}
}

func defaultFormat(kind Kind, n int) string {
	return fmt.Sprintf("[[%s_%d]]", strings.ToUpper(string(kind)), n)
}

func (r *Redactor) policy(kind Kind) Policy {
	if p, ok := r.cfg.Policies[kind]; ok {
		return p
	}
	return PolicyOff
}

// Redact rewrites every detected span according to its policy.
func (r *Redactor) Redact(text string) Result {
	res := Result{Counts: map[Kind]int{}}
	found := r.spans(text)
	if len(found) == 0 {
		res.Text = text
		return res
	}
	var b strings.Builder
	last := 0
	for _, sp := range found {
		b.WriteString(text[last:sp.start])
		if r.policy(sp.kind) == PolicyMask {
			b.WriteString(maskValue(sp.value, r.cfg.MaskKeep))
			res.Spans = append(res.Spans, Match{Kind: sp.kind, Value: sp.value})
		} else {
			token := r.token(sp.kind, sp.value)
			b.WriteString(token)
			res.Spans = append(res.Spans, Match{Kind: sp.kind, Value: sp.value, Placeholder: token})
		}
		res.Counts[sp.kind]++
		last = sp.end
	}
	b.WriteString(text[last:])
	res.Text = b.String()
	return res
}

func (r *Redactor) token(kind Kind, value string) string {
	key := string(kind) + "\x00" + value
	if tok, ok := r.byValue[key]; ok {
		return tok
	}
	r.next[kind]++
	tok := r.cfg.Format(kind, r.next[kind])
	r.byValue[key] = tok
	r.byToken[tok] = value
	return tok
}

func maskValue(value string, keep int) string {
	runes := []rune(value)
	if len(runes) <= keep+2 {
		return strings.Repeat("*", len(runes))
	}
	return string(runes[:keep]) + strings.Repeat("*", len(runes)-keep-2) + string(runes[len(runes)-2:])
}

// Restore replaces known placeholders in one linear pass. Placeholders are
// written as [[KIND_N]], so the scanner only looks for that shape and falls
// back to copying bytes verbatim. Unknown shapes are left untouched.
func (r *Redactor) Restore(text string) string {
	if len(r.byToken) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		if text[i] == '[' && i+1 < len(text) && text[i+1] == '[' {
			if end := strings.Index(text[i:], "]]"); end > 0 && end <= 48 {
				candidate := text[i : i+end+2]
				if value, ok := r.byToken[candidate]; ok {
					b.WriteString(value)
					i += end + 2
					continue
				}
			}
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

// Mapping returns a copy of the placeholder-to-value table.
func (r *Redactor) Mapping() map[string]string {
	out := make(map[string]string, len(r.byToken))
	for k, v := range r.byToken {
		out[k] = v
	}
	return out
}

// LoadMapping adds entries from a previously sealed mapping.
func (r *Redactor) LoadMapping(m map[string]string) {
	for tok, val := range m {
		if tok == "" || val == "" {
			continue
		}
		r.byToken[tok] = val
	}
}

// Seal encrypts the current mapping with the caller's key.
func (r *Redactor) Seal(key []byte) ([]byte, error) { return SealMapping(key, r.Mapping()) }

// SealMapping encrypts a mapping with AES-GCM and a random nonce.
func SealMapping(key []byte, mapping map[string]string) ([]byte, error) {
	plain, err := json.Marshal(mapping)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(deriveKey(key))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

// OpenMapping decrypts a sealed mapping; a wrong key or tampering fails closed.
func OpenMapping(key, data []byte) (map[string]string, error) {
	block, err := aes.NewCipher(deriveKey(key))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(data) < gcm.NonceSize() {
		return nil, errors.New("redact: mapping too short")
	}
	nonce, body := data[:gcm.NonceSize()], data[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, body, nil)
	if err != nil {
		return nil, errors.New("redact: mapping authentication failed")
	}
	out := map[string]string{}
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func deriveKey(key []byte) []byte {
	sum := sha256.Sum256(key)
	return sum[:]
}

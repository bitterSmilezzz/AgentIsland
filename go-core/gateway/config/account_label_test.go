package config

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"agentisland.local/core/gateway/ledger"
)

// accountProbeConfig is a minimal valid config so only the account label varies.
func accountProbeConfig(account string) Config {
	cfg := Default()
	cfg.Tokens = []Token{{ID: "local", Hash: "sha256:abc", AllowModels: []string{"m"}}}
	cfg.Upstreams = []Upstream{{Name: "up", BaseURL: "https://api.example.com/v1", AuthRef: "ENV:K", Models: []string{"m"}, Account: account}}
	cfg.Routes = []Route{{Model: "m", Strategy: "order", Members: []string{"up"}}}
	return cfg
}

// TestAccountLabelBoundCountsEncodedBytes pins what the bound measures: the
// bytes the journal stores, not the characters a person typed. A quote, a
// backslash, a control character or U+2028 each cost more than one byte, and a
// four-byte rune costs four — character counting under-reports all of them.
func TestAccountLabelBoundCountsEncodedBytes(t *testing.T) {
	// 150 emoji are 150 characters but 600 encoded bytes: over the bound even
	// though the character count alone would pass.
	emoji := strings.Repeat("\U0001F600", 150)
	if utf8len(emoji) >= MaxAccountBytes {
		t.Fatal("fixture is wrong: the emoji string must be under the bound by characters")
	}
	if err := Validate(accountProbeConfig(emoji), nil); err == nil {
		t.Fatalf("%d encoded bytes must be refused", encodedLen(emoji))
	} else if !strings.Contains(err.Error(), fmt.Sprintf("at most %d bytes", MaxAccountBytes)) {
		t.Fatalf("the refusal must name the byte bound: %v", err)
	}
	// One escaped quote costs two bytes; a control character costs six.
	control := strings.Repeat("\u0007", MaxAccountBytes/6)
	if err := Validate(accountProbeConfig(control+"x"), nil); err == nil {
		t.Fatal("control characters expand in JSON and must be counted")
	}
	if err := Validate(accountProbeConfig(strings.Repeat("界", MaxAccountBytes/3)), nil); err != nil {
		t.Fatalf("a label exactly at the encoded bound must be accepted: %v", err)
	}
}

// TestValidateRefusesAccountLabelThatCouldNotBeWritten pins where the bound is
// enforced: at load, where the operator can fix it, rather than per request as
// "ledger unavailable".
func TestValidateRefusesAccountLabelThatCouldNotBeWritten(t *testing.T) {
	if err := Validate(accountProbeConfig("team-a"), nil); err != nil {
		t.Fatalf("a normal label must be accepted: %v", err)
	}
	err := Validate(accountProbeConfig("team-"+strings.Repeat("a", MaxAccountBytes)), nil)
	if err == nil {
		t.Fatal("a label over the encoded bound must be refused")
	}
	if !strings.Contains(err.Error(), "account") {
		t.Fatalf("the refusal must name the field: %v", err)
	}
	if err := Validate(accountProbeConfig("a\nb"), nil); err == nil {
		t.Fatal("a multi-line label must still be refused")
	}
}

// TestAccountLabelAloneCannotExceedTheRecord is the narrow claim the bound
// supports: with everything else at a realistic size, the account field at its
// limit still leaves the record under ledger.MaxRecordBytes. It does not claim
// the record is bounded overall — the other Intent fields are unbounded.
func TestAccountLabelAloneCannotExceedTheRecord(t *testing.T) {
	measure := func(account string) int {
		entry := ledger.Intent{
			Version: ledger.SchemaVersion, ID: strings.Repeat("a", 32), RequestID: strings.Repeat("b", 32),
			Attempt: 2, AtMS: 1796104761518, Token: strings.Repeat("t", 24), Model: strings.Repeat("m", 24),
			Upstream: strings.Repeat("u", 20), Strategy: "weight",
			Redacted:  map[string]int{"email": 2, "phone": 3},
			Requested: strings.Repeat("r", 24), Routing: "alias:" + strings.Repeat("x", 24),
			Tags:    []string{strings.Repeat("l", 12), "tagged_by:" + strings.Repeat("s", 12), "rewrite_applied:" + strings.Repeat("q", 12)},
			Project: strings.Repeat("p", 16), Account: account,
		}
		line, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		return len(line)
	}
	atLimit := measure(strings.Repeat("\U0001F600", MaxAccountBytes/4))
	if atLimit > ledger.MaxRecordBytes {
		t.Fatalf("the account field at its limit must not push the record over: %d > %d", atLimit, ledger.MaxRecordBytes)
	}
	if atLimit <= measure("") {
		t.Fatal("the label must actually enlarge the record; the probe is not measuring it")
	}
}

func utf8len(value string) int { return len([]rune(value)) }

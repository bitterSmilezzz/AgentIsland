package render

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"testing"
)

// Signature is the Feishu bot HMAC. It was previously only exercised
// indirectly by preview rendering (where it is masked out), so the one value
// that actually has to be right before a request is accepted had no direct
// assertion. A wrong sign is rejected by Feishu; this pins the formula
// expressed by the Feishu docs: key = "<timestamp>\n<secret>", message empty,
// HMAC-SHA256, base64.
func TestSignatureMatchesTheFeishuFormula(t *testing.T) {
	const timestamp = 1700000000
	// Fake test material: the key is derived from it, and the vector below is
	// the result of the formula, not a credential from anywhere.
	const probeKey = "test-material"

	// Independent recomputation, not a copy of the implementation.
	mac := hmac.New(sha256.New, []byte(strconv.FormatInt(timestamp, 10)+"\n"+probeKey))
	want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if got := Signature(timestamp, probeKey); got != want {
		t.Fatalf("Signature = %q, want %q", got, want)
	}

	// A fixed vector read from the Feishu documentation formula: this literal
	// must not change without the API contract changing.
	if got := Signature(1700000000, "test-material"); got != "UxePvDtHZaNy/OqnalKrvO0HrDhFyHrPpt7I05TYh3g=" {
		t.Fatalf("fixed vector changed: %q", got)
	}
}

// The signature is the key material for the request: the secret is the key,
// so swapping either input must change the answer, and the same inputs must
// always give the same answer.
func TestSignatureDependsOnBothInputs(t *testing.T) {
	base := Signature(1700000000, "secret-a")
	if base == "" || strings.Contains(base, " ") {
		t.Fatalf("a signature must be a base64 token, got %q", base)
	}
	if Signature(1700000000, "secret-a") != base {
		t.Fatal("the signature must be deterministic")
	}
	if Signature(1700000001, "secret-a") == base {
		t.Fatal("a different timestamp must change the signature")
	}
	if Signature(1700000000, "secret-b") == base {
		t.Fatal("a different secret must change the signature")
	}
	// An empty secret is still a distinct key, not the same as a missing one.
	if Signature(1700000000, "") == Signature(0, "") {
		t.Fatal("timestamp 0 and 1700000000 must not produce the same signature")
	}
}

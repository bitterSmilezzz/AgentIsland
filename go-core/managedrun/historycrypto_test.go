package managedrun

import (
	"bytes"
	"testing"
)

// TASK-05 的加密原语判据，移植自 managed_history_crypto.rs 的测试。这里的重点是
// 「失败关闭」：任何一处身份不符、密钥不符或被篡改，都必须报认证失败，
// 而不是返回一段看起来能用的正文。

func historyKey() []byte {
	key := make([]byte, HistoryKeyBytes)
	for i := range key {
		key[i] = 0x5a
	}
	return key
}

func historyIdentity() ContentIdentity {
	return ContentIdentity{ProjectID: "project-1", RunID: "run-2", ArtifactID: "artifact-3", ContentVersion: 4}
}

func TestHistoryEnvelopeRoundTripsWithoutExposingPlaintext(t *testing.T) {
	plain := []byte("plan: never persist this as plaintext")
	envelope, err := SealHistory(historyKey(), historyIdentity(), plain)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !bytes.HasPrefix(envelope, []byte(historyMagic)) {
		t.Fatalf("the envelope must carry the magic: %q", envelope[:4])
	}
	if bytes.Contains(envelope, plain) {
		t.Fatal("the plaintext must not appear in the envelope")
	}
	opened, err := OpenHistory(historyKey(), historyIdentity(), envelope)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !bytes.Equal(opened, plain) {
		t.Fatalf("round trip: %q", opened)
	}
}

func TestHistorySealUsesAFreshNonceEveryTime(t *testing.T) {
	plain := []byte("same input")
	first, err := SealHistory(historyKey(), historyIdentity(), plain)
	if err != nil {
		t.Fatal(err)
	}
	second, err := SealHistory(historyKey(), historyIdentity(), plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, second) {
		t.Fatal("a reused nonce would make two seals of the same bytes identical")
	}
	for _, envelope := range [][]byte{first, second} {
		if _, err := OpenHistory(historyKey(), historyIdentity(), envelope); err != nil {
			t.Fatalf("open: %v", err)
		}
	}
}

func TestHistoryTamperingWrongKeyAndWrongIdentityFailClosed(t *testing.T) {
	envelope, err := SealHistory(historyKey(), historyIdentity(), []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}

	tampered := append([]byte(nil), envelope...)
	tampered[len(tampered)-1] ^= 0x80
	if _, err := OpenHistory(historyKey(), historyIdentity(), tampered); err != CryptoAuthentication {
		t.Fatalf("a flipped tag byte: %v", err)
	}

	otherKey := make([]byte, HistoryKeyBytes)
	for i := range otherKey {
		otherKey[i] = 0xa5
	}
	if _, err := OpenHistory(otherKey, historyIdentity(), envelope); err != CryptoAuthentication {
		t.Fatalf("a wrong key: %v", err)
	}

	// Every field of the identity is bound in: changing any one of them must
	// break authentication, or one run's content could be read as another's.
	for _, wrong := range []struct {
		name  string
		apply func(*ContentIdentity)
	}{{
		"project", func(identity *ContentIdentity) { identity.ProjectID = "project-2" },
	}, {
		"run", func(identity *ContentIdentity) { identity.RunID = "run-9" },
	}, {
		"artifact", func(identity *ContentIdentity) { identity.ArtifactID = "artifact-8" },
	}, {
		"version", func(identity *ContentIdentity) { identity.ContentVersion = 5 },
	}} {
		identity := historyIdentity()
		wrong.apply(&identity)
		if _, err := OpenHistory(historyKey(), identity, envelope); err != CryptoAuthentication {
			t.Fatalf("a wrong %s: %v", wrong.name, err)
		}
	}
}

func TestHistoryForeignDataTruncationAndUnknownFormatAreDistinct(t *testing.T) {
	if _, err := OpenHistory(historyKey(), historyIdentity(), []byte("foreign")); err != CryptoNotEnvelope {
		t.Fatalf("foreign bytes: %v", err)
	}
	if _, err := OpenHistory(historyKey(), historyIdentity(), []byte(historyMagic)); err != CryptoTruncated {
		t.Fatalf("magic only: %v", err)
	}

	envelope, err := SealHistory(historyKey(), historyIdentity(), []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	unknown := append([]byte(nil), envelope...)
	unknown[len(historyMagic)] = historyVersion + 1
	if _, err := OpenHistory(historyKey(), historyIdentity(), unknown); err != CryptoUnsupportedFormat {
		t.Fatalf("an unknown version: %v", err)
	}
	if _, err := OpenHistory(historyKey(), historyIdentity(), envelope[:historyHeaderLen+historyTagLen-1]); err != CryptoTruncated {
		t.Fatalf("one byte short: %v", err)
	}
}

func TestHistoryEmptyIdentityAndZeroVersionAreRejected(t *testing.T) {
	for _, invalid := range []struct {
		name     string
		identity ContentIdentity
	}{{
		"empty project", ContentIdentity{RunID: "run-2", ArtifactID: "artifact-3", ContentVersion: 4},
	}, {
		"empty run", ContentIdentity{ProjectID: "project-1", ArtifactID: "artifact-3", ContentVersion: 4},
	}, {
		"zero version", ContentIdentity{ProjectID: "project-1", RunID: "run-2", ArtifactID: "artifact-3"},
	}} {
		if _, err := SealHistory(historyKey(), invalid.identity, []byte("body")); err != CryptoInvalidIdentity {
			t.Fatalf("%s: %v", invalid.name, err)
		}
	}
}

func TestHistoryKeyLengthIsEnforced(t *testing.T) {
	if _, err := SealHistory([]byte("short"), historyIdentity(), []byte("body")); err != CryptoInvalidKey {
		t.Fatalf("short key: %v", err)
	}
	generated, err := GenerateHistoryKey()
	if err != nil {
		t.Fatal(err)
	}
	if len(generated) != HistoryKeyBytes {
		t.Fatalf("generated key length: %d", len(generated))
	}
	if _, err := SealHistory(generated, historyIdentity(), []byte("body")); err != nil {
		t.Fatalf("seal with a generated key: %v", err)
	}
}

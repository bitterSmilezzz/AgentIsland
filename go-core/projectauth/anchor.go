package projectauth

import (
	"crypto/sha256"
	"encoding/json"
	"unicode/utf8"
)

const (
	anchorFormatVersion = 1
	maxAnchorBytes      = 1024
	anchorPending       = "pending"
	anchorCommitted     = "committed"
)

// CredentialAnchor stores the byte-level policy anchor in the OS credential
// store. Readers and writers must hold the policy lock across transactions.
// A nil read means the entry is absent. An unreadable entry is an error.
type CredentialAnchor interface {
	Read() ([]byte, error)
	Write([]byte) error
}

type anchorRecord struct {
	FormatVersion int      `json:"format_version"`
	Epoch         string   `json:"epoch"`
	Revision      uint64   `json:"revision"`
	PolicyDigest  [32]byte `json:"policy_digest"`
	Phase         string   `json:"phase"`
}

func decodeAnchor(body []byte) (anchorRecord, error) {
	if len(body) > maxAnchorBytes || !utf8.Valid(body) {
		return anchorRecord{}, ErrAnchorMismatch
	}
	fields, err := jsonObject(body)
	if err != nil || !exactFields(fields, []string{"format_version", "epoch", "revision", "policy_digest", "phase"}) || !validByteArray(fields["policy_digest"], sha256.Size) {
		return anchorRecord{}, ErrAnchorMismatch
	}
	var record anchorRecord
	if json.Unmarshal(body, &record) != nil || record.FormatVersion != anchorFormatVersion || record.Revision == 0 || !validUUID(record.Epoch) {
		return anchorRecord{}, ErrAnchorMismatch
	}
	if record.Phase != anchorPending && record.Phase != anchorCommitted {
		return anchorRecord{}, ErrAnchorMismatch
	}
	return record, nil
}

// verifyPolicy checks the exact stored bytes and the policy identity. The
// caller decides whether a pending record must be recovered before use.
func (record anchorRecord) verifyPolicy(body []byte) (Document, error) {
	if sha256.Sum256(body) != record.PolicyDigest {
		return Document{}, ErrAnchorMismatch
	}
	document, err := Decode(body, false)
	if err != nil || document.Epoch != record.Epoch || document.Revision != record.Revision {
		return Document{}, ErrAnchorMismatch
	}
	return document, nil
}

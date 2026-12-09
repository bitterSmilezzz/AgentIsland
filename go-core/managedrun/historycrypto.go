package managedrun

// TASK-05: the encryption primitive for a managed run's own history. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/managed_history_crypto.rs.
// The archive's header says the same thing this file says: it is not connected to
// task JSON, file storage or any command, and no caller may use it to persist
// content until managed-run authorization is wired. It takes a key; it never
// reads a keychain and never opens a file.
//
// The envelope is MAGIC || version || nonce || ciphertext || tag, and every field
// of the logical identity travels in the AAD, length-prefixed so two different
// field splits cannot produce the same bytes. That is what makes swapping any one
// field an authentication failure instead of a silent misread.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
)

const (
	historyMagic   = "AIHM"
	historyVersion = 1
	// HistoryKeyBytes is the data key length: AES-256.
	HistoryKeyBytes = 32
	historyNonceLen = 12
	historyTagLen   = 16
	historyMaxID    = 1024
)

// CryptoRefusal names each failing state separately: the caller's recovery
// differs, and "authentication failed" must not be reported as "not our
// envelope".
type CryptoRefusal string

const (
	CryptoNotEnvelope       CryptoRefusal = "not_managed_history_envelope"
	CryptoUnsupportedFormat CryptoRefusal = "unsupported_managed_history_format"
	CryptoTruncated         CryptoRefusal = "truncated_managed_history_envelope"
	CryptoInvalidIdentity   CryptoRefusal = "invalid_managed_history_identity"
	CryptoInvalidKey        CryptoRefusal = "invalid_managed_history_key"
	CryptoAuthentication    CryptoRefusal = "managed_history_authentication_failed"
)

func (r CryptoRefusal) Error() string {
	switch r {
	case CryptoNotEnvelope:
		return "内容不是 AgentIsland 自有执行历史密文"
	case CryptoUnsupportedFormat:
		return "自有执行历史密文格式暂不支持"
	case CryptoTruncated:
		return "自有执行历史密文不完整"
	case CryptoInvalidIdentity:
		return "自有执行历史身份无效"
	case CryptoInvalidKey:
		return "自有执行历史密钥格式无效"
	case CryptoAuthentication:
		return "自有执行历史认证失败，内容或身份可能已变化"
	}
	return string(r)
}

// ContentIdentity is the logical identity bound into the ciphertext. Version
// starts at 1; zero is refused because it would make one identity replay as
// another.
type ContentIdentity struct {
	ProjectID      string
	RunID          string
	ArtifactID     string
	ContentVersion uint64
}

// historyCacheHeader is the fixed envelope prefix: magic, version, nonce.
const historyHeaderLen = 4 + 1 + historyNonceLen

func newHistoryKey(bytes []byte) ([]byte, error) {
	if len(bytes) != HistoryKeyBytes {
		return nil, CryptoInvalidKey
	}
	key := make([]byte, HistoryKeyBytes)
	copy(key, bytes)
	return key, nil
}

// GenerateHistoryKey returns a fresh random data key. The caller owns it; this
// package never stores one.
func GenerateHistoryKey() ([]byte, error) {
	key := make([]byte, HistoryKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, errors.New("自有执行历史加密操作失败")
	}
	return key, nil
}

func historyAAD(identity ContentIdentity) ([]byte, error) {
	if identity.ContentVersion == 0 {
		return nil, CryptoInvalidIdentity
	}
	fields := []string{identity.ProjectID, identity.RunID, identity.ArtifactID}
	for _, field := range fields {
		if field == "" || len(field) > historyMaxID {
			return nil, CryptoInvalidIdentity
		}
	}
	aad := make([]byte, 0, 4+1+3*4+len(fields[0])+len(fields[1])+len(fields[2])+8)
	aad = append(aad, historyMagic...)
	aad = append(aad, historyVersion)
	for _, field := range fields {
		length := uint32(len(field))
		aad = binary.BigEndian.AppendUint32(aad, length)
		aad = append(aad, field...)
	}
	aad = binary.BigEndian.AppendUint64(aad, identity.ContentVersion)
	return aad, nil
}

func historyGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, CryptoInvalidKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("自有执行历史加密操作失败")
	}
	return gcm, nil
}

// SealHistory encrypts content for the given identity. A fresh random nonce is
// generated per call, so sealing the same bytes twice yields different envelopes.
func SealHistory(key []byte, identity ContentIdentity, plaintext []byte) ([]byte, error) {
	key, err := newHistoryKey(key)
	if err != nil {
		return nil, err
	}
	aad, err := historyAAD(identity)
	if err != nil {
		return nil, err
	}
	gcm, err := historyGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, historyNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, errors.New("自有执行历史加密操作失败")
	}
	envelope := make([]byte, 0, historyHeaderLen+len(plaintext)+historyTagLen)
	envelope = append(envelope, historyMagic...)
	envelope = append(envelope, historyVersion)
	envelope = append(envelope, nonce...)
	envelope = gcm.Seal(envelope, nonce, plaintext, aad)
	return envelope, nil
}

// OpenHistory returns the plaintext only after the whole AEAD check passes. Every
// refusal is distinct so a caller can tell a foreign blob from a tampered one.
func OpenHistory(key []byte, identity ContentIdentity, envelope []byte) ([]byte, error) {
	if len(envelope) < len(historyMagic) {
		return nil, CryptoTruncated
	}
	if string(envelope[:len(historyMagic)]) != historyMagic {
		return nil, CryptoNotEnvelope
	}
	if len(envelope) < historyHeaderLen+historyTagLen {
		return nil, CryptoTruncated
	}
	if envelope[len(historyMagic)] != historyVersion {
		return nil, CryptoUnsupportedFormat
	}
	key, err := newHistoryKey(key)
	if err != nil {
		return nil, err
	}
	aad, err := historyAAD(identity)
	if err != nil {
		return nil, err
	}
	gcm, err := historyGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := envelope[len(historyMagic)+1 : historyHeaderLen]
	plaintext, err := gcm.Open(nil, nonce, envelope[historyHeaderLen:], aad)
	if err != nil {
		return nil, CryptoAuthentication
	}
	return plaintext, nil
}

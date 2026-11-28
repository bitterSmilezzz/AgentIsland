package provider

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

// Encrypted backup container (GW-09).
//
// The file holds ciphertext only: neither the name nor the content reveals
// what is inside. The key is derived from the passphrase with
// PBKDF2-HMAC-SHA256 over a random salt kept in the header; the passphrase
// itself is never written to disk or to a log.
//
// A wrong passphrase must fail loudly: AEAD verification failure is reported
// as an error, never as partial plaintext (partial plaintext would convince
// the user the backup is good when it is not).
//
// Container layout: magic(4) + version(1) + salt(16) + nonce(12) + ciphertext+tag.
const (
	backupMagic     = "AIBK"
	backupVersion   = byte(1)
	backupSaltLen   = 16
	backupKeyLen    = 32
	backupNonceLen  = 12
	backupHeaderLen = len(backupMagic) + 1 + backupSaltLen + backupNonceLen
	// OWASP 2023 recommendation for PBKDF2-HMAC-SHA256. Each encrypt or
	// decrypt costs roughly 0.2-0.5s on purpose: backups are rare, and
	// offline guessing must be expensive.
	backupIterations = 210_000
)

// BackupError keeps a stable machine-readable code next to the message.
type BackupError struct {
	Code    string
	Message string
}

func (e BackupError) Error() string { return e.Message }

func backupError(code, message string) error { return BackupError{Code: code, Message: message} }

func backupErr(code, message string) error { return backupError(code, message) }

// EncryptBackup seals plaintext into a self-describing container.
func EncryptBackup(plaintext []byte, passphrase string) ([]byte, error) {
	if passphrase == "" {
		return nil, backupErr("internal", "加解密内部错误")
	}
	salt := make([]byte, backupSaltLen)
	nonce := make([]byte, backupNonceLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, backupErr("internal", "加解密内部错误")
	}
	if _, err := rand.Read(nonce); err != nil {
		return nil, backupErr("internal", "加解密内部错误")
	}
	key, err := deriveBackupKey(passphrase, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, backupErr("internal", "加解密内部错误")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, backupErr("internal", "加解密内部错误")
	}
	// Empty AAD matches the Rust implementation byte for byte.
	sealed := gcm.Seal(nil, nonce, plaintext, nil)
	out := make([]byte, 0, backupHeaderLen+len(sealed))
	out = append(out, backupMagic...)
	out = append(out, backupVersion)
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

// DecryptBackup opens a container. A wrong passphrase and a tampered file
// both fail with the same error: telling them apart would tell an attacker
// the passphrase was correct.
func DecryptBackup(container []byte, passphrase string) ([]byte, error) {
	if len(container) < backupHeaderLen {
		return nil, backupErr("truncated", "备份文件不完整")
	}
	if string(container[:4]) != backupMagic {
		return nil, backupErr("not_a_backup", "这不是 AgentIsland 的加密备份文件")
	}
	if container[4] != backupVersion {
		return nil, backupErr("not_a_backup", "这不是 AgentIsland 的加密备份文件")
	}
	salt := container[5 : 5+backupSaltLen]
	nonce := container[5+backupSaltLen : backupHeaderLen]
	key, err := deriveBackupKey(passphrase, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, backupErr("internal", "加解密内部错误")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, backupErr("internal", "加解密内部错误")
	}
	plain, err := gcm.Open(nil, nonce, container[backupHeaderLen:], nil)
	if err != nil {
		return nil, backupErr("decrypt_failed", "口令不对，或文件已被改动")
	}
	return plain, nil
}

func deriveBackupKey(passphrase string, salt []byte) ([]byte, error) {
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, backupIterations, backupKeyLen)
	if err != nil {
		return nil, backupErr("internal", "加解密内部错误")
	}
	return key, nil
}

var _ = errors.New

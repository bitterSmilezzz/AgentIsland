package managedrun

// TASK-05: the per-project data key store.
//
// Ported from archive/rust-final-2026-11-29:app/src-tauri/src/managed_history_key.rs.
// That file's own header says the same thing this one says: the interface is
// complete, but nothing connects it to a task write path until managed-run
// authorization is wired. It also fixes the service name and the refusing states,
// and both are kept verbatim -- an entry created by the Rust build stays readable
// here only if the service name matches.
//
// Three rules the archive spells out, and which this file keeps:
//
//   - create is create-only: a project that already has a key must not have it
//     overwritten, because overwriting it would silently orphan every segment
//     ever sealed with the old key;
//   - a missing key is NOT a reason to fall back to plaintext, and a missing key
//     is not a reason to re-create one either: the ciphertext stays, the caller
//     is told the key is missing;
//   - platforms without a settled secret store refuse rather than invent one.

import "errors"

// ManagedHistoryKeyService is the keychain service this store owns. It is
// deliberately different from the remote-notification service (
// com.agentisland.remote) and from the project-authorization anchor
// (dev.agentisland.managed-run-policy): one service name per purpose is what
// keeps a key from one subsystem readable as another.
const ManagedHistoryKeyService = "com.agentisland.managed-history.v1"

// KeyStoreError is one refusing state per value. The caller's next step differs
// per value, and "keychain refused" must not be reported as "no key yet".
type KeyStoreError string

const (
	KeyInvalidProjectID    KeyStoreError = "invalid_project_id"
	KeyAlreadyExists       KeyStoreError = "project_key_already_exists"
	KeyMissing             KeyStoreError = "project_key_missing"
	KeyInvalid             KeyStoreError = "project_key_invalid"
	KeychainUnavailable    KeyStoreError = "project_keychain_unavailable"
	KeyUnsupportedPlatform KeyStoreError = "project_key_store_unsupported"
	KeyOperationFailed     KeyStoreError = "project_key_store_failed"
)

func (e KeyStoreError) Error() string {
	switch e {
	case KeyInvalidProjectID:
		return "项目身份无效，无法访问自有执行历史密钥"
	case KeyAlreadyExists:
		return "该项目已有自有执行历史密钥，未覆盖原密钥"
	case KeyMissing:
		return "项目自有执行历史密钥不存在；密文仍保留，未回退明文"
	case KeyInvalid:
		return "项目自有执行历史密钥格式无效；密文仍保留"
	case KeychainUnavailable:
		return "macOS 钥匙串不可用或拒绝访问；请解锁钥匙串并允许 AgentIsland 访问后重试，历史密文仍保留"
	case KeyUnsupportedPlatform:
		return "本平台尚未接入自有执行历史安全凭据库，写入已关闭"
	}
	return "项目自有执行历史密钥操作失败，密文仍保留"
}

// ProjectKeyStore is the interface the archive defines, kept as an interface so a
// test can substitute one without touching the keychain.
type ProjectKeyStore interface {
	// Create generates a fresh key and publishes it create-only. It must only be
	// called on an explicit first enable, and never to "recover" a missing key.
	Create(projectID string) error
	Load(projectID string) ([]byte, error)
	Delete(projectID string) error
}

// PlatformProjectKeyStore is the one production implementation.
type PlatformProjectKeyStore struct{}

func accountForProject(projectID string) (string, error) {
	// The account is the project id itself. An empty id, an over-long id or one
	// carrying a NUL is refused rather than sanitised: a rewritten id would let
	// two projects share one keychain entry, which is an aliasing bug.
	if projectID == "" || len(projectID) > keyMaxProjectID {
		return "", KeyInvalidProjectID
	}
	for _, c := range projectID {
		if c == 0 {
			return "", KeyInvalidProjectID
		}
	}
	return projectID, nil
}

const keyMaxProjectID = 1024

func (PlatformProjectKeyStore) Create(projectID string) error {
	account, err := accountForProject(projectID)
	if err != nil {
		return err
	}
	key, err := GenerateHistoryKey()
	if err != nil {
		return KeyOperationFailed
	}
	if err := platformKeyCreate(account, key); err != nil {
		return err
	}
	return nil
}

func (PlatformProjectKeyStore) Load(projectID string) ([]byte, error) {
	account, err := accountForProject(projectID)
	if err != nil {
		return nil, err
	}
	body, err := platformKeyLoad(account)
	if err != nil {
		return nil, err
	}
	// A stored key of the wrong length is not a key: it would fail every seal
	// anyway, and reporting it as "missing" would send the caller to create one.
	if len(body) != HistoryKeyBytes {
		return nil, KeyInvalid
	}
	return body, nil
}

func (PlatformProjectKeyStore) Delete(projectID string) error {
	account, err := accountForProject(projectID)
	if err != nil {
		return err
	}
	return platformKeyDelete(account)
}

var _ ProjectKeyStore = PlatformProjectKeyStore{}

var errStoreUnsupported = errors.New("managed history key store is not available on this platform")

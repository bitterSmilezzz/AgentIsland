//go:build !darwin || !cgo

package managedrun

// TASK-05: the refusing half of the project key store.
//
// Every entry point answers KeyUnsupportedPlatform. This is the archive's own
// decision ("其他平台明确拒绝"), not a placeholder: inventing a secret store on
// a platform whose keychain semantics were never verified would be worse than
// saying no, because a "key store" that silently loses the key makes every
// segment unreadable while looking healthy.

func platformKeyCreate(string, []byte) error { return KeyUnsupportedPlatform }

func platformKeyLoad(string) ([]byte, error) { return nil, KeyUnsupportedPlatform }

func platformKeyDelete(string) error { return KeyUnsupportedPlatform }

//go:build darwin && cgo

package managedrun

// TASK-05: the macOS keychain half of the project key store.
//
// Same native calls as the archive (which used the file-based user Keychain
// through the keyring crate), and the same shape as go-core/remote/secret_darwin.go:
// SecKeychainFindGenericPassword / Add / Modify / Delete, with a create-only path
// that refuses when the item already exists.
//
// Why a separate cgo block rather than reusing remote's: the service name is part
// of the key's identity. Sharing one native helper across two services would make
// "which service am I writing" a parameter, and the one thing this file must not
// get wrong is which service it writes.

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

#pragma clang diagnostic ignored "-Wdeprecated-declarations"

static const char history_service[] = "com.agentisland.managed-history.v1";

static OSStatus history_find(const char *account, UInt32 *length, void **bytes, SecKeychainItemRef *item) {
	return SecKeychainFindGenericPassword(NULL,
		sizeof(history_service) - 1, history_service,
		(unsigned int)strlen(account), account, length, bytes, item);
}

static int history_exists(const char *account) {
	SecKeychainItemRef item = NULL;
	OSStatus status = history_find(account, NULL, NULL, &item);
	if (status == errSecSuccess && item != NULL) {
		CFRelease(item);
	}
	return status == errSecSuccess;
}

static int history_read(const char *account, UInt32 *length, void **bytes) {
	return history_find(account, length, bytes, NULL);
}

static void history_free(void *bytes) {
	SecKeychainItemFreeContent(NULL, bytes);
}

static int history_create(const char *account, UInt32 length, const void *bytes) {
	if (history_exists(account)) {
		return errSecDuplicateItem;
	}
	return SecKeychainAddGenericPassword(NULL,
		sizeof(history_service) - 1, history_service,
		(unsigned int)strlen(account), account, length, bytes, NULL);
}

static int history_delete(const char *account) {
	SecKeychainItemRef item = NULL;
	OSStatus status = history_find(account, NULL, NULL, &item);
	if (status != errSecSuccess || item == NULL) {
		return status == errSecItemNotFound ? errSecItemNotFound : (int)status;
	}
	status = SecKeychainItemDelete(item);
	CFRelease(item);
	return status;
}
*/
import "C"

import (
	"strings"
	"unsafe"
)

func keyAccount(account string) (*C.char, bool) {
	if account == "" || strings.ContainsRune(account, 0) {
		return nil, false
	}
	return C.CString(account), true
}

func platformKeyCreate(account string, key []byte) error {
	pointer, ok := keyAccount(account)
	if !ok {
		return KeyInvalidProjectID
	}
	defer C.free(unsafe.Pointer(pointer))
	status := C.history_create(pointer, C.UInt32(len(key)), unsafe.Pointer(&key[0]))
	if status == C.errSecDuplicateItem {
		// Create-only: overwriting would orphan every segment sealed with the old
		// key, so an existing entry is a refusal and not something to update.
		return KeyAlreadyExists
	}
	if status != C.errSecSuccess {
		return KeychainUnavailable
	}
	return nil
}

func platformKeyLoad(account string) ([]byte, error) {
	pointer, ok := keyAccount(account)
	if !ok {
		return nil, KeyInvalidProjectID
	}
	defer C.free(unsafe.Pointer(pointer))
	var length C.UInt32
	var data unsafe.Pointer
	status := C.history_read(pointer, &length, &data)
	if status == C.errSecItemNotFound {
		return nil, KeyMissing
	}
	if status != C.errSecSuccess || data == nil {
		return nil, KeychainUnavailable
	}
	defer C.history_free(data)
	if length == 0 {
		return nil, KeyInvalid
	}
	return C.GoBytes(data, C.int(length)), nil
}

func platformKeyDelete(account string) error {
	pointer, ok := keyAccount(account)
	if !ok {
		return KeyInvalidProjectID
	}
	defer C.free(unsafe.Pointer(pointer))
	status := C.history_delete(pointer)
	if status == C.errSecItemNotFound {
		return KeyMissing
	}
	if status != C.errSecSuccess {
		return KeychainUnavailable
	}
	return nil
}

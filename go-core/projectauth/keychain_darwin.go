//go:build cgo

package projectauth

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>

// The Rust keyring backend uses the file-based user Keychain. Keeping the
// same native calls preserves existing entries and their access controls.
#pragma clang diagnostic ignored "-Wdeprecated-declarations"

static OSStatus policy_keychain(const char *path, SecKeychainRef *out) {
	if (path != NULL) {
		return SecKeychainOpen(path, out);
	}
	return SecKeychainCopyDomainDefault(kSecPreferencesDomainUser, out);
}

static const char policy_service[] = "dev.agentisland.managed-run-policy";
static const char policy_account[] = "authorization-anchor-v1";

static OSStatus find_policy_anchor(SecKeychainRef keychain, UInt32 *length, void **bytes,
		SecKeychainItemRef *item) {
	return SecKeychainFindGenericPassword(keychain,
		sizeof(policy_service) - 1, policy_service, sizeof(policy_account) - 1, policy_account,
		length, bytes, item);
}

static OSStatus read_policy_anchor(SecKeychainRef keychain, UInt32 *length, void **bytes) {
	return find_policy_anchor(keychain, length, bytes, NULL);
}

static void free_policy_anchor(void *bytes) {
	SecKeychainItemFreeContent(NULL, bytes);
}

static OSStatus write_policy_anchor(SecKeychainRef keychain, UInt32 length, const void *bytes) {
	SecKeychainItemRef item = NULL;
	OSStatus status = find_policy_anchor(keychain, NULL, NULL, &item);
	if (status == errSecSuccess) {
		status = SecKeychainItemModifyAttributesAndData(item, NULL, length, bytes);
		CFRelease(item);
		return status;
	}
	if (status != errSecItemNotFound) {
		return status;
	}
	return SecKeychainAddGenericPassword(keychain,
		sizeof(policy_service) - 1, policy_service, sizeof(policy_account) - 1, policy_account,
		length, bytes, NULL);
}

static void release_policy_keychain(SecKeychainRef keychain) {
	CFRelease(keychain);
}
*/
import "C"

import "unsafe"

func anchorSupported() bool { return true }

type nativeAnchor struct {
	// The zero value selects the same user Keychain as Rust.
	path string
}

func (anchor nativeAnchor) open() (C.SecKeychainRef, error) {
	var path *C.char
	if anchor.path != "" {
		path = C.CString(anchor.path)
		defer C.free(unsafe.Pointer(path))
	}
	var keychain C.SecKeychainRef
	if C.policy_keychain(path, &keychain) != C.errSecSuccess {
		return 0, ErrAnchorUnavailable
	}
	return keychain, nil
}

func (anchor nativeAnchor) Read() ([]byte, error) {
	keychain, err := anchor.open()
	if err != nil {
		return nil, err
	}
	defer C.release_policy_keychain(keychain)
	var length C.UInt32
	var data unsafe.Pointer
	status := C.read_policy_anchor(keychain, &length, &data)
	if status == C.errSecItemNotFound {
		return nil, nil
	}
	if status != C.errSecSuccess {
		return nil, ErrAnchorUnavailable
	}
	if data != nil {
		defer C.free_policy_anchor(data)
	}
	if length == 0 || length > maxAnchorBytes || data == nil {
		return nil, ErrAnchorMismatch
	}
	body := C.GoBytes(data, C.int(length))
	if _, err := decodeAnchor(body); err != nil {
		return nil, err
	}
	return body, nil
}

func (anchor nativeAnchor) Write(body []byte) error {
	if _, err := decodeAnchor(body); err != nil {
		return err
	}
	keychain, err := anchor.open()
	if err != nil {
		return err
	}
	defer C.release_policy_keychain(keychain)
	if C.write_policy_anchor(keychain, C.UInt32(len(body)), unsafe.Pointer(&body[0])) != C.errSecSuccess {
		return ErrAnchorUnavailable
	}
	return nil
}

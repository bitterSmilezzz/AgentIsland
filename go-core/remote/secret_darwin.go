//go:build darwin && cgo

package remote

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

#pragma clang diagnostic ignored "-Wdeprecated-declarations"

static const char secret_service[] = "com.agentisland.remote";

static OSStatus find_secret(const char *account, UInt32 *length, void **bytes, SecKeychainItemRef *item) {
	return SecKeychainFindGenericPassword(NULL,
		sizeof(secret_service) - 1, secret_service,
		(unsigned int)strlen(account), account, length, bytes, item);
}

static int secret_exists(const char *account) {
	SecKeychainItemRef item = NULL;
	OSStatus status = find_secret(account, NULL, NULL, &item);
	if (status == errSecSuccess && item != NULL) {
		CFRelease(item);
	}
	return status == errSecSuccess;
}

static int secret_read(const char *account, UInt32 *length, void **bytes) {
	return find_secret(account, length, bytes, NULL);
}

static void secret_free(void *bytes) {
	SecKeychainItemFreeContent(NULL, bytes);
}

static int secret_write(const char *account, UInt32 length, const void *bytes) {
	SecKeychainItemRef item = NULL;
	OSStatus status = find_secret(account, NULL, NULL, &item);
	if (status == errSecSuccess) {
		status = SecKeychainItemModifyAttributesAndData(item, NULL, length, bytes);
		CFRelease(item);
		return status;
	}
	if (status != errSecItemNotFound) {
		return status;
	}
	return SecKeychainAddGenericPassword(NULL,
		sizeof(secret_service) - 1, secret_service,
		(unsigned int)strlen(account), account, length, bytes, NULL);
}

static int secret_remove(const char *account) {
	SecKeychainItemRef item = NULL;
	OSStatus status = find_secret(account, NULL, NULL, &item);
	if (status != errSecSuccess || item == NULL) {
		return 0;
	}
	status = SecKeychainItemDelete(item);
	CFRelease(item);
	return status == errSecSuccess;
}
*/
import "C"

import (
	"errors"
	"strings"
	"unsafe"
)

type nativeSecrets struct{}

func accountFor(name string) (*C.char, bool) {
	if name == "" || strings.ContainsRune(name, 0) {
		return nil, false
	}
	return C.CString(name), true
}

func (nativeSecrets) exists(name string) bool {
	account, ok := accountFor(name)
	if !ok {
		return false
	}
	defer C.free(unsafe.Pointer(account))
	return C.secret_exists(account) != 0
}

func (nativeSecrets) read(name string) (string, bool) {
	account, ok := accountFor(name)
	if !ok {
		return "", false
	}
	defer C.free(unsafe.Pointer(account))
	var length C.UInt32
	var data unsafe.Pointer
	if C.secret_read(account, &length, &data) != C.errSecSuccess || data == nil {
		return "", false
	}
	defer C.secret_free(data)
	if length == 0 {
		return "", true
	}
	return string(C.GoBytes(data, C.int(length))), true
}

func (nativeSecrets) write(name, value string) error {
	account, ok := accountFor(name)
	if !ok {
		return errors.New("条目名为空")
	}
	defer C.free(unsafe.Pointer(account))
	var pointer unsafe.Pointer
	size := len(value)
	if size > 0 {
		pointer = unsafe.Pointer(&[]byte(value)[0])
	}
	if C.secret_write(account, C.UInt32(size), pointer) != C.errSecSuccess {
		return errors.New("系统钥匙串拒绝了写入（代码标识变更后需在弹窗选择允许）")
	}
	return nil
}

func (nativeSecrets) remove(name string) bool {
	account, ok := accountFor(name)
	if !ok {
		return false
	}
	defer C.free(unsafe.Pointer(account))
	return C.secret_remove(account) != 0
}
